// Package docker implements sandbox.Runtime with Docker containers.
package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/baby-hero-404/aicli/sandbox"
	"github.com/baby-hero-404/aicli/sandbox/internal/watch"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"
	"go.opentelemetry.io/otel"
)

// Container labels set on every sandbox container created by Runtime.
const (
	LabelApp       = "app"
	LabelSandbox   = "aicli.sandbox"
	LabelManagedBy = "aicli.managed"
	LabelTaskID    = "aicli.task_id"
	LabelCreatedAt = "aicli.created_at"
	// LabelLease holds CommandRequest.LeaseID.
	LabelLease = "aicli.lease"
)

// DefaultImage is the image Runtime uses when Config.Image is empty: the reference image built
// from docker/base (make image-base).
const DefaultImage = "aicli/base:latest"

const tracerName = "github.com/baby-hero-404/aicli/sandbox/docker"

// logDrainTimeout bounds how long Run waits, once the log stream is closed, for an output write
// that is already in progress to finish.
const logDrainTimeout = 5 * time.Second

// Config configures a Docker runtime.
type Config struct {
	Image             string
	WorkspaceRoot     string
	MemoryBytes       int64
	NanoCPUs          int64
	DisableNetworking bool
	// CapDrop lists Linux capabilities removed from every container. Nil means the hardened
	// default, ["ALL"]; a non-nil empty slice keeps Docker's default capability set.
	CapDrop []string
	// SecurityOpt is passed to every container as is. Nil means the hardened default,
	// ["no-new-privileges"]; a non-nil empty slice passes nothing.
	SecurityOpt []string
	// PidsLimit caps the number of processes in every container. Zero means DefaultPidsLimit;
	// a negative value means no cap.
	PidsLimit int64
	// ReadonlyRootfs makes the image's file system read-only. The home directory and /tmp are then
	// empty file systems in memory, which count towards MemoryBytes; what the image keeps in its
	// home directory is not visible. Mounts are not affected.
	ReadonlyRootfs bool
}

// DefaultPidsLimit is Config.PidsLimit when it is zero.
const DefaultPidsLimit int64 = 512

// Runtime runs sandbox requests as Docker containers. It implements sandbox.Runtime.
type Runtime struct {
	client *client.Client
	config Config

	holderMu sync.Mutex
	holder   sandbox.Holder // cached by Holder
}

var (
	_ sandbox.Runtime        = (*Runtime)(nil)
	_ sandbox.BinaryResolver = (*Runtime)(nil)
	_ sandbox.Reclaimer      = (*Runtime)(nil)
)

// New connects to the Docker daemon configured by the environment (DOCKER_HOST etc.).
func New(config Config) (*Runtime, error) {
	if config.Image == "" {
		config.Image = DefaultImage
	}
	if config.WorkspaceRoot == "" {
		config.WorkspaceRoot = sandbox.DefaultWorkspaceRoot
	}
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, fmt.Errorf("create docker client: %w", err)
	}
	return &Runtime{client: cli, config: config}, nil
}

// resolveImage returns requestImage if set, falling back to the runtime's
// configured default image otherwise — the "empty = today's exact behavior"
// contract sandbox.CommandRequest.Image documents, so a caller that never opts into
// per-runtime image selection (i.e. everything before Manager
// existed) is unaffected.
func (r *Runtime) resolveImage(requestImage string) string {
	if requestImage != "" {
		return requestImage
	}
	return r.config.Image
}

// Health reports whether the Docker daemon is reachable.
func (r *Runtime) Health(ctx context.Context) error {
	if _, err := r.client.Ping(ctx, client.PingOptions{}); err != nil {
		return fmt.Errorf("ping docker daemon: %w", err)
	}
	return nil
}

// Prewarm pulls the configured image when it is not present locally.
func (r *Runtime) Prewarm(ctx context.Context) error {
	// First check if the image already exists locally.
	_, err := r.client.ImageInspect(ctx, r.config.Image)
	if err == nil {
		return nil
	}

	reader, err := r.client.ImagePull(ctx, r.config.Image, client.ImagePullOptions{})
	if err != nil {
		return fmt.Errorf("pull sandbox image: %w", err)
	}
	defer reader.Close()
	_, _ = io.Copy(io.Discard, reader)
	return nil
}

// hostConfig builds the HostConfig shared by every container the runtime creates. The
// hardening fields of Config are copied, so the caller cannot change a running runtime by
// editing its own slices later. A zero Config is hardened: all capabilities dropped,
// no-new-privileges, and a process cap; each can be opted out of explicitly.
func (r *Runtime) hostConfig(networkMode container.NetworkMode, mounts []mount.Mount) *container.HostConfig {
	hc := &container.HostConfig{
		NetworkMode: networkMode,
		Resources: container.Resources{
			Memory:   r.config.MemoryBytes,
			NanoCPUs: r.config.NanoCPUs,
		},
		Mounts: mounts,
	}
	switch {
	case r.config.CapDrop == nil:
		hc.CapDrop = []string{"ALL"}
	case len(r.config.CapDrop) > 0:
		hc.CapDrop = append([]string(nil), r.config.CapDrop...)
	}
	switch {
	case r.config.SecurityOpt == nil:
		hc.SecurityOpt = []string{"no-new-privileges"}
	case len(r.config.SecurityOpt) > 0:
		hc.SecurityOpt = append([]string(nil), r.config.SecurityOpt...)
	}
	switch limit := r.config.PidsLimit; {
	case limit == 0:
		limit = DefaultPidsLimit
		hc.Resources.PidsLimit = &limit
	case limit > 0:
		hc.Resources.PidsLimit = &limit
	}
	if r.config.ReadonlyRootfs {
		hc.ReadonlyRootfs = true
		// Docker's own default for these is noexec, which would stop builds and unpacked programs.
		hc.Tmpfs = map[string]string{"/tmp": "exec,mode=1777", sandbox.HomeDir: "exec,mode=0777"}
	}
	return hc
}

// resolveNetworkMode maps the requested mode to the mode the container will
// actually run with, resolving sandbox.NetworkModeDefault against the runtime's
// DisableNetworking config. This single resolution point feeds both policy
// validation and ContainerCreate, so the two can never disagree about
// whether the container has network access.
//
// "bridge"/default-with-networking resolve to Docker's own default bridge
// network ("bridge") — NAT'd egress, no host-namespace sharing. This used
// to literally return "host" (full host network-namespace access: every
// interface, every 127.0.0.1 service on the host, visible to the
// container), which contradicted both the sandbox.NetworkModeBridge name and
// policy.go's SecretEnv exposure gating, which assumes bridge is a lower-
// exposure mode than host. sandbox.NetworkModeNone is unaffected.
func (r *Runtime) resolveNetworkMode(requested string) string {
	if requested == sandbox.NetworkModeBridge || (requested == sandbox.NetworkModeDefault && !r.config.DisableNetworking) {
		return "bridge"
	}
	return sandbox.NetworkModeNone
}

// sessionMountsOverlap checks if the target path is already covered by a SessionMount
// (e.g. SessionMounts mounts "/home/agent/.claude" and target is "/home/agent/.claude/.credentials.json")
func sessionMountsOverlap(target string, sessionMounts map[string]string) bool {
	for smTarget := range sessionMounts {
		if target == smTarget || strings.HasPrefix(target, smTarget+"/") {
			return true
		}
	}
	return false
}

// Run executes req in a new container and removes it afterwards. The workspace is mounted at
// /workspace; credential files, session mounts, cache mounts and the logs directory are mounted
// as requested. Idle and loop watchdogs kill a stalled process, and credential files the process
// rewrote are returned in CommandResult.UpdatedCredentialFiles.
func (r *Runtime) Run(ctx context.Context, req sandbox.CommandRequest) (result *sandbox.CommandResult, err error) {
	ctx, span := otel.Tracer(tracerName).Start(ctx, "sandbox.docker.run")
	defer span.End()
	resolvedNetworkMode := r.resolveNetworkMode(req.NetworkMode)
	if err := sandbox.ValidateRequest(req, resolvedNetworkMode); err != nil {
		return nil, err
	}
	if len(req.Command) == 0 {
		return nil, fmt.Errorf("docker command is required")
	}
	if req.CollectDir != "" {
		return nil, errors.New("docker: collecting files from HOME is not supported; image profiles need the host runtime")
	}
	workspace := req.Workspace
	if workspace == "" {
		workspace = sandbox.WorkspacePath(r.config.WorkspaceRoot, req.TaskID)
	}
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		return nil, fmt.Errorf("create sandbox workspace: %w", err)
	}

	envMap := req.MergedEnv()

	mounts := []mount.Mount{
		{
			Type:   mount.TypeBind,
			Source: workspace,
			Target: "/workspace",
		},
	}

	if req.LogsHostDir != "" {
		if err := os.MkdirAll(req.LogsHostDir, 0o755); err != nil {
			return nil, fmt.Errorf("create sandbox logs dir: %w", err)
		}
		mounts = append(mounts, mount.Mount{
			Type:   mount.TypeBind,
			Source: req.LogsHostDir,
			Target: sandbox.LogsContainerDir,
		})
	}

	if req.StateDir != "" {
		// The run's own files, outside the workspace: read-only unless the CLI must write there.
		mounts = append(mounts, mount.Mount{
			Type: mount.TypeBind, Source: req.StateDir, Target: sandbox.StateDir, ReadOnly: !req.StateWritable,
		})
	}

	for targetContainerPath, hostPath := range req.SessionMounts {
		// Ensure the host path exists
		if err := os.MkdirAll(hostPath, 0o777); err != nil {
			return nil, fmt.Errorf("create session mount dir: %w", err)
		}
		mounts = append(mounts, mount.Mount{
			Type:   mount.TypeBind,
			Source: hostPath,
			Target: targetContainerPath,
		})
	}

	mounts = append(mounts, readOnlyMounts(req)...)

	// Package caches the caller asked for (sandbox.Manager fills these from its cache root).
	// Writable, since installing anything not yet cached writes into them.
	for target, host := range req.ExtraCacheMounts {
		if err := os.MkdirAll(host, 0o777); err != nil {
			return nil, fmt.Errorf("create cache mount dir: %w", err)
		}
		mounts = append(mounts, mount.Mount{Type: mount.TypeBind, Source: host, Target: target})
	}

	// Sandboxes never see the host user's HOME: no auth directories and no package caches
	// are mounted implicitly. Every run starts from the image's own (fresh) /home/agent and
	// receives only what the caller passes explicitly via CredentialFiles and SessionMounts,
	// so concurrent runs for different accounts cannot see each other's state or the host's.

	// For credential files, they are typically small files containing OAuth
	// tokens or API keys (e.g. .claude.json, .gemini/antigravity-oauth-token).
	// Because Docker cannot reliably bind-mount single files from the host
	// while supporting atomic renames (which these CLIs do when refreshing
	// tokens), we stage them in a temporary directory on the host and mount
	// the whole parent directories.

	credentialHostPaths := make(map[string]stagedFile, len(req.CredentialFiles))
	keepStaged := false // set when the files may be the only copy of a login, or still in use
	if len(req.CredentialFiles) > 0 {
		credDir, err := os.MkdirTemp("", stagingPrefix+"*")
		if err != nil {
			return nil, fmt.Errorf("create credential staging dir: %w", err)
		}
		defer func() {
			if !keepStaged {
				_ = os.RemoveAll(credDir)
			}
		}()

		// Recreate the exact file layout inside credDir OR write directly to a SessionMount
		for targetContainerPath, content := range req.CredentialFiles {
			var smContainerPath, smHostPath string
			isCovered := false
			for smTarget, smHost := range req.SessionMounts {
				if targetContainerPath == smTarget || strings.HasPrefix(targetContainerPath, smTarget+"/") {
					isCovered = true
					smContainerPath = smTarget
					smHostPath = smHost
					break
				}
			}

			if isCovered {
				// The path is already mapped by a SessionMount (e.g. ~/.claude).
				// Write the credential directly into the host session directory.
				relPath := strings.TrimPrefix(targetContainerPath, smContainerPath)
				hostPath := filepath.Join(smHostPath, relPath)

				if err := os.MkdirAll(filepath.Dir(hostPath), 0o777); err != nil {
					return nil, fmt.Errorf("create credential subdirs in session: %w", err)
				}
				// 0o666, not owner-only: bind mounts carry host-side
				// permission bits as-is with no UID remapping, and the container's fixed "agent" UID
				// is not generally the same UID as the host server process
				// writing this file.
				if err := os.WriteFile(hostPath, []byte(content), 0o666); err != nil {
					return nil, fmt.Errorf("write credential file in session: %w", err)
				}
				credentialHostPaths[targetContainerPath] = stagedFile{Dir: smHostPath, Name: strings.TrimPrefix(relPath, "/")}
				continue
			}

			// e.g. "/home/agent/.claude/.credentials.json" -> "home/agent/.claude/.credentials.json"
			relPath := strings.TrimPrefix(targetContainerPath, "/")
			hostPath := filepath.Join(credDir, relPath)

			if err := os.MkdirAll(filepath.Dir(hostPath), 0o777); err != nil {
				return nil, fmt.Errorf("create credential subdirs: %w", err)
			}

			// 0o666 allows read/write from any UID inside the container
			if err := os.WriteFile(hostPath, []byte(content), 0o666); err != nil {
				return nil, fmt.Errorf("write credential file: %w", err)
			}

			// We need this map for extracting updated files later
			credentialHostPaths[targetContainerPath] = stagedFile{Dir: credDir, Name: relPath}
		}

		// Figure out the highest-level directories to mount so that atomic renames work.
		// Mounting individual files breaks atomic rename (rename(2) returns EXDEV).
		// Recorded before the container exists, so whatever a crash leaves can be found again.
		if err := writeStagingRecord(credDir, req.LeaseID, credentialHostPaths); err != nil {
			return nil, err
		}

		mountTargets := make(map[string]bool)
		for targetContainerPath := range req.CredentialFiles {
			// If it was written to a SessionMount, it doesn't need its own mount target
			if sessionMountsOverlap(targetContainerPath, req.SessionMounts) {
				continue
			}

			rel, err := filepath.Rel(sandbox.HomeDir, targetContainerPath)
			if err == nil && !strings.HasPrefix(rel, "..") && rel != "." && strings.Contains(rel, string(filepath.Separator)) {
				// E.g. target="/home/agent/.claude/.credentials.json", rel=".claude/.credentials.json"
				// Top-level child of /home/agent is ".claude"
				parts := strings.Split(rel, string(filepath.Separator))
				topLevel := filepath.Join(sandbox.HomeDir, parts[0])
				mountTargets[topLevel] = true
			} else {
				// Either outside sandbox.HomeDir, or it's a file right in the home directory
				// (e.g. "/home/agent/.claude.json"). In this case, we have to mount it directly.
				mountTargets[targetContainerPath] = true
			}
		}

		for targetContainerPath := range mountTargets {
			relPath := strings.TrimPrefix(targetContainerPath, "/")
			hostPath := filepath.Join(credDir, relPath)

			// If it's a directory, ensure it is fully writable by the agent user
			if stat, err := os.Stat(hostPath); err == nil && stat.IsDir() {
				os.Chmod(hostPath, 0o777)
			}

			mounts = append(mounts, mount.Mount{
				Type:   mount.TypeBind,
				Source: hostPath,
				Target: targetContainerPath,
			})
		}
	}

	env := make([]string, 0, len(envMap))
	for key, value := range envMap {
		env = append(env, key+"="+value)
	}

	networkMode := container.NetworkMode(resolvedNetworkMode)

	// The run budget starts here, after host-side staging, so copying credential
	// directories never eats into the command's own timeout.
	if req.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, req.Timeout)
		defer cancel()
	}

	workingDir, err := containerWorkDir(req.WorkDir)
	if err != nil {
		return nil, err
	}
	withStdin := req.Stdin != nil || req.StdinStream != nil
	createResp, err := r.client.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image:      r.resolveImage(req.Image),
			Cmd:        req.Command,
			Env:        env,
			WorkingDir: workingDir,
			Labels:     r.buildLabels(req),
			// With stdin the container's input is attached and closed after the bytes are
			// written, so the process sees EOF; without it stdin stays closed.
			OpenStdin:   withStdin,
			AttachStdin: withStdin,
			StdinOnce:   withStdin,
		},
		HostConfig: r.hostConfig(networkMode, mounts),
	})
	if err != nil {
		return nil, fmt.Errorf("create docker container: %w", err)
	}
	containerID := createResp.ID
	var started, exited bool
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
		defer cancel()
		timeout := 5
		_, _ = r.client.ContainerStop(cctx, containerID, client.ContainerStopOptions{Timeout: &timeout})
		_, rmErr := r.client.ContainerRemove(cctx, containerID, client.ContainerRemoveOptions{Force: true})
		if !started {
			return
		}
		doubt := false // about what became of the login: Reclaim then reads the files again
		if !exited && rmErr != nil && !r.confirmStopped(containerID) {
			err, doubt = errors.Join(err, sandbox.ErrNotStopped), true
		}
		// Only now are the login files final: a container that did not stop at the first attempt could
		// still replace a token.
		updated, readErr := updatedCredentials(req, credentialHostPaths)
		if readErr != nil {
			err, doubt = errors.Join(err, fmt.Errorf("%w, or what it did to its login: %w", sandbox.ErrNotStopped, readErr)), true
		}
		if result != nil {
			result.UpdatedCredentialFiles = updated
		}
		// Kept until the lease holder has stored them and calls Discard.
		keepStaged = req.LeaseID != "" && (doubt || len(updated) > 0)
	}()
	// interrupted is what a run that did not end by itself still returns beside its error, with any login
	// that the command refreshed, which the deferred function above adds.
	interrupted := func(stdout, stderr string) *sandbox.CommandResult {
		r.stopContainer(containerID, killGrace(req))
		return &sandbox.CommandResult{
			ExitCode: 137, Stdout: strings.TrimSpace(stdout), Stderr: strings.TrimSpace(stderr),
		}
	}

	var stdinDone chan struct{}
	if withStdin {
		attach, err := r.client.ContainerAttach(ctx, containerID, client.ContainerAttachOptions{Stream: true, Stdin: true})
		if err != nil {
			return nil, fmt.Errorf("attach docker container stdin: %w", err)
		}
		defer attach.Close()
		stdinDone = make(chan struct{})
		go func() {
			defer close(stdinDone)
			writeStdin(attach.Conn, req.StdinReader())
		}()
	}

	started = true // even when the call fails: a cancelled request may still have been carried out
	if _, err := r.client.ContainerStart(ctx, containerID, client.ContainerStartOptions{}); err != nil {
		res := interrupted("", "")
		res.ExitCode = -1 // it may never have run
		return res, fmt.Errorf("start docker container: %w", err)
	}

	// Stream logs with Follow:true starting right after the container
	// starts, rather than fetching the whole buffer with ContainerLogs after
	// ContainerWait returns (the old behavior): a container killed mid-run
	// (OOM, host restart, context cancellation) left no trace at all under
	// the old approach, since ContainerWait never resolved and the
	// after-the-fact ContainerLogs call was never reached. Streaming
	// concurrently with the wait means a real-time on-disk copy (via
	// req.LogFilePath) survives up to the
	// point of failure even when the container itself never exits cleanly.
	grace := killGrace(req)
	var stallMu sync.Mutex
	var stallReason string
	// stop ends the run for reason: a graceful stop first, a kill after the grace. The first
	// reason wins. It runs in its own goroutine because ContainerStop blocks until the container
	// is down, and the caller is a log-copy goroutine or the watchdog.
	stop := func(reason string) {
		stallMu.Lock()
		if stallReason == "" && reason != "" {
			stallReason = reason
		}
		stallMu.Unlock()
		go r.stopContainer(containerID, grace)
	}
	stdout, stderr, logsErrCh, logCloser, activity, loopDet, err := r.streamContainerLogs(ctx, containerID, req, func() { stop(sandbox.KillReasonOutputLimit) })
	if err != nil {
		return interrupted("", ""), err
	}
	defer logCloser()

	// watch.Stall polls
	// the same activity/loop trackers streamContainerLogs just wired up and
	// force-kills the container the first time either condition trips,
	// independent of — and normally well before — req.Timeout's absolute
	// cap. watchdogDone stops it once the container has exited on its own
	// (success, normal failure, or ctx cancellation below) so it never
	// races a kill against an already-finished run.
	idleTimeout := req.IdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = sandbox.DefaultIdleTimeout
	}
	watchdogDone := make(chan struct{})
	defer close(watchdogDone)
	go watch.Stall(watchdogDone, activity, loopDet, idleTimeout, 5*time.Second, stop)

	waitResp := r.client.ContainerWait(ctx, containerID, client.ContainerWaitOptions{Condition: container.WaitConditionNotRunning})
	waitCh, errCh := waitResp.Result, waitResp.Error
	var statusCode int64
	select {
	case err := <-errCh:
		if err != nil {
			return interrupted(stdout.String(), stderr.String()), fmt.Errorf("wait for docker container: %w", err)
		}
	case waitResp := <-waitCh:
		statusCode, exited = waitResp.StatusCode, true
	case <-ctx.Done():
		// A cancelled or timed-out run is stopped gracefully (SIGTERM, then SIGKILL after the
		// grace) and torn down before returning, so the caller never sees a half-dead
		// container. The output seen so far is returned beside the error, with any login the CLI
		// refreshed: the token it replaced may be spent.
		res := interrupted("", "")
		select {
		case <-logsErrCh:
		case <-time.After(2 * time.Second):
		}
		res.Stdout, res.Stderr = strings.TrimSpace(stdout.String()), strings.TrimSpace(stderr.String())
		res.OutputLimitExceeded = stdout.Exceeded() || stderr.Exceeded()
		res.OutputTruncated = stdout.Truncated() || stderr.Truncated()
		return res, ctx.Err()
	}

	// The container has stopped; the log stream should reach EOF on its own
	// shortly after (Follow:true ends once the container's output is fully
	// drained). Give it a bounded grace period rather than blocking forever
	// on a stream that, in principle, could hang.
	select {
	case <-logsErrCh:
	case <-time.After(5 * time.Second):
	case <-ctx.Done():
	}

	stallMu.Lock()
	killed := stallReason != ""
	killReason := stallReason
	stallMu.Unlock()

	// stallReason only covers kills our own watch.Stall watchdog
	// initiated. A container can also die from an external SIGKILL — most
	// commonly the kernel/cgroup OOM killer enforcing r.config.MemoryBytes —
	// which surfaces only as statusCode 137 via ContainerWait with no
	// stallReason set. Docker's inspect API carries the authoritative
	// OOMKilled flag for exactly this case, so check it rather than
	// guessing from the exit code alone.
	if !killed && statusCode == 137 {
		if inspect, err := r.client.ContainerInspect(context.Background(), containerID, client.ContainerInspectOptions{}); err == nil && inspect.Container.State != nil && inspect.Container.State.OOMKilled {
			killed = true
			killReason = sandbox.KillReasonOOM
		}
	}

	image := r.imageInfo(ctx, containerID, req.Image)
	imageName := image.ID
	if imageName == "" {
		imageName = image.Ref
	}
	return &sandbox.CommandResult{
		ExitCode:            int(statusCode),
		Stdout:              strings.TrimSpace(stdout.String()),
		Stderr:              strings.TrimSpace(stderr.String()),
		Killed:              killed,
		KillReason:          killReason,
		OutputLimitExceeded: stdout.Exceeded() || stderr.Exceeded(),
		OutputTruncated:     stdout.Truncated() || stderr.Truncated(),
		Image:               imageName, ImageInfo: image,
		NetworkMode: resolvedNetworkMode,
	}, nil
}

// Resolve the ID from the container, since the tag may have moved during the run.
func (r *Runtime) imageInfo(ctx context.Context, containerID, requested string) sandbox.ImageInfo {
	info := sandbox.ImageInfo{Ref: r.resolveImage(requested)}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	inspect, err := r.client.ContainerInspect(ctx, containerID, client.ContainerInspectOptions{})
	if err != nil {
		return info
	}
	info.ID = inspect.Container.Image
	if info.ID != "" {
		if res, err := r.client.ImageInspect(ctx, info.ID); err == nil && len(res.RepoDigests) > 0 {
			info.RepoDigest = res.RepoDigests[0]
		}
	}
	return info
}

// cleanupTimeout bounds stopping and removing a container, so a daemon that stopped answering
// cannot hold the caller for ever.
const cleanupTimeout = 30 * time.Second

// inspectTimeout bounds one question to the daemon.
const inspectTimeout = 5 * time.Second

func killGrace(req sandbox.CommandRequest) time.Duration {
	if req.KillGrace > 0 {
		return req.KillGrace
	}
	return sandbox.DefaultKillGrace
}

// confirmStopped reports whether the daemon says the container is gone or no longer running.
func (r *Runtime) confirmStopped(containerID string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), inspectTimeout)
	defer cancel()
	list, err := r.client.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: make(client.Filters).Add("id", containerID)})
	if err != nil {
		return false
	}
	for _, c := range list.Items {
		if !orphanState(c.State) {
			return false
		}
	}
	return true
}

// updatedCredentials returns the credential files whose content differs from what was staged. One that the
// command deleted is left out; one that cannot be read is an error, because it may hold a new token.
func updatedCredentials(req sandbox.CommandRequest, files map[string]stagedFile) (map[string]string, error) {
	var out map[string]string
	var errs []error
	for target, file := range files {
		data, err := file.read()
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, fmt.Errorf("read back a credential file: %w", err))
			}
			continue
		}
		if string(data) == req.CredentialFiles[target] {
			continue
		}
		if out == nil {
			out = make(map[string]string)
		}
		out[target] = string(data)
	}
	return out, errors.Join(errs...)
}

// stopContainer asks the container to stop, waits up to grace (rounded up to whole seconds, the
// API's resolution) and kills it if it is still running. Errors are ignored: the container may
// already be gone, and the caller's own error is what matters.
func (r *Runtime) stopContainer(containerID string, grace time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), grace+cleanupTimeout)
	defer cancel()
	seconds := int(math.Ceil(grace.Seconds()))
	_, _ = r.client.ContainerStop(ctx, containerID, client.ContainerStopOptions{Timeout: &seconds})
	_, _ = r.client.ContainerKill(ctx, containerID, client.ContainerKillOptions{Signal: "SIGKILL"})
}

// streamContainerLogs attaches to containerID's log stream with Follow:true
// and copies it into in-memory stdout/stderr buffers as it arrives — plus,
// if logFilePath is non-empty, into a real-time combined on-disk copy via
// io.MultiWriter. The returned error
// channel receives the copy goroutine's terminal error (nil on clean EOF)
// exactly once; the returned closer must be deferred by the caller to stop
// the stream and release the log file handle.
// streamContainerLogs additionally returns the watch.Activity/watch.LoopDetector
// that observed every byte
// written to either stream, so Run's watchdog can poll them without a second
// pass over the output.
func (r *Runtime) streamContainerLogs(ctx context.Context, containerID string, req sandbox.CommandRequest, onExceed func()) (*watch.Capture, *watch.Capture, chan error, func(), *watch.Activity, *watch.LoopDetector, error) {
	logFilePath, output := req.LogFilePath, req.Output
	// Once open, the stream outlives ctx: a run that is stopped for its time limit still prints
	// something on SIGTERM. The closer, or the end of the container, ends it.
	logCtx, cancelLogs := context.WithCancel(context.WithoutCancel(ctx))
	opening := context.AfterFunc(ctx, cancelLogs)
	logReader, err := r.client.ContainerLogs(logCtx, containerID, client.ContainerLogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Follow:     true,
	})
	if !opening() && err == nil {
		_ = logReader.Close()
		err = ctx.Err()
	}
	if err != nil {
		cancelLogs()
		return nil, nil, nil, nil, nil, nil, fmt.Errorf("read docker container logs: %w", err)
	}

	stdoutBuf := watch.NewCapture(req.MaxCaptureBytes, req.MaxOutputBytes, onExceed)
	stderrBuf := watch.NewCapture(req.MaxCaptureBytes, req.MaxOutputBytes, onExceed)
	var stdoutW, stderrW io.Writer = stdoutBuf, stderrBuf

	var logFile *os.File
	if logFilePath != "" {
		if err := os.MkdirAll(filepath.Dir(logFilePath), 0o700); err != nil {
			logReader.Close()
			cancelLogs()
			return nil, nil, nil, nil, nil, nil, fmt.Errorf("create run log dir: %w", err)
		}
		// O_APPEND, not O_TRUNC: a retried run reusing the same log file
		// path (e.g. task retry re-running the same step) should not erase
		// the previous attempt's trace, matching the checkpoint/artifact
		// append conventions used elsewhere in this package.
		logFile, err = os.OpenFile(logFilePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			logReader.Close()
			cancelLogs()
			return nil, nil, nil, nil, nil, nil, fmt.Errorf("open run log file: %w", err)
		}
		fw := watch.NewSyncWriter(logFile) // a full disk must not end the copying
		stdoutW = io.MultiWriter(stdoutBuf, fw)
		stderrW = io.MultiWriter(stderrBuf, fw)
	}

	// watch.Activity/watch.LoopDetector both wrap the already-composed
	// stdout/stderr writers so they observe exactly what's buffered/logged,
	// then feed watch.Stall in Run — a single shared pair across stdout
	// and stderr, since a hallucinating agent's repeated error can land on
	// either stream depending on the CLI.
	activity := watch.NewActivity(io.Discard)
	loopDet := watch.NewLoopDetector(io.Discard)
	if req.LogWriter != nil {
		lw := watch.NewSyncWriter(req.LogWriter)
		stdoutW, stderrW = io.MultiWriter(stdoutW, lw), io.MultiWriter(stderrW, lw)
	}
	if req.StdoutLog != nil {
		stdoutW = io.MultiWriter(stdoutW, watch.NewSyncWriter(req.StdoutLog))
	}
	if req.StderrLog != nil {
		stderrW = io.MultiWriter(stderrW, watch.NewSyncWriter(req.StderrLog))
	}
	if req.StructuredStdout {
		// Repeated lines are normal in an event stream; stderr is still watched for loops.
		stdoutW = io.MultiWriter(stdoutW, activity)
	} else {
		stdoutW = io.MultiWriter(stdoutW, activity, loopDet)
	}
	stderrW = io.MultiWriter(stderrW, activity, loopDet)
	if output != nil {
		// Last, so the buffers, log file and watchdogs have seen a chunk before the caller does.
		stdoutW = io.MultiWriter(stdoutW, output)
	}

	errCh := make(chan error, 1)
	copyDone := make(chan struct{})
	go func() {
		defer close(copyDone)
		_, copyErr := stdcopy.StdCopy(stdoutW, stderrW, logReader)
		errCh <- copyErr
	}()

	// The closer also waits for the copy goroutine: it writes to output (the caller's event
	// sink), and sandbox.CommandRequest.Output promises no writes after Run returns.
	closer := func() {
		_ = logReader.Close()
		cancelLogs()
		select {
		case <-copyDone:
		case <-time.After(logDrainTimeout):
		}
		if logFile != nil {
			_ = logFile.Close()
		}
	}
	return stdoutBuf, stderrBuf, errCh, closer, activity, loopDet, nil
}

// RunInteractive runs req attached to a PTY, streaming stdin and output until the process exits
// or ctx ends. Only the workspace is mounted (at /workspace); it is meant for login sessions.
func (r *Runtime) RunInteractive(ctx context.Context, req sandbox.CommandRequest, stdin io.Reader, stdout, stderr io.Writer) error {
	ctx, span := otel.Tracer(tracerName).Start(ctx, "sandbox.docker.runInteractive")
	defer span.End()
	resolvedNetworkMode := r.resolveNetworkMode(req.NetworkMode)
	if err := sandbox.ValidateRequest(req, resolvedNetworkMode); err != nil {
		return err
	}
	if len(req.Command) == 0 {
		return fmt.Errorf("docker command is required")
	}

	workspace := req.Workspace
	if workspace == "" {
		workspace = sandbox.WorkspacePath(r.config.WorkspaceRoot, req.TaskID)
	}
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		return fmt.Errorf("create sandbox workspace: %w", err)
	}

	envMap := req.MergedEnv()
	mounts := []mount.Mount{
		{
			Type:   mount.TypeBind,
			Source: workspace,
			Target: "/workspace",
		},
	}
	// Login sessions need the same host-installed CLIs as runs.
	mounts = append(mounts, readOnlyMounts(req)...)
	env := make([]string, 0, len(envMap))
	for key, value := range envMap {
		env = append(env, key+"="+value)
	}
	networkMode := container.NetworkMode(resolvedNetworkMode)

	createResp, err := r.client.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image:        r.resolveImage(req.Image),
			Cmd:          req.Command,
			Env:          env,
			WorkingDir:   "/workspace",
			Tty:          true,
			OpenStdin:    true,
			AttachStdin:  true,
			AttachStdout: true,
			AttachStderr: true,
			Labels:       r.buildLabels(req),
		},
		HostConfig: r.hostConfig(networkMode, mounts),
	})
	if err != nil {
		return fmt.Errorf("create interactive docker container: %w", err)
	}
	containerID := createResp.ID
	defer func() {
		timeout := 5
		_, _ = r.client.ContainerStop(context.Background(), containerID, client.ContainerStopOptions{Timeout: &timeout})
		_, _ = r.client.ContainerRemove(context.Background(), containerID, client.ContainerRemoveOptions{Force: true})
	}()

	attachResp, err := r.client.ContainerAttach(ctx, containerID, client.ContainerAttachOptions{
		Stream: true,
		Stdin:  true,
		Stdout: true,
		Stderr: true,
	})
	if err != nil {
		return fmt.Errorf("attach to docker container: %w", err)
	}
	defer attachResp.Close()

	// Connect streams
	go func() {
		_, _ = io.Copy(attachResp.Conn, stdin)
	}()
	// Tty=true merges stdout and stderr, but we can copy it to both just in case
	stdoutDone := make(chan struct{})
	go func() {
		defer close(stdoutDone)
		_, _ = io.Copy(stdout, attachResp.Reader)
	}()

	if _, err := r.client.ContainerStart(ctx, containerID, client.ContainerStartOptions{}); err != nil {
		return fmt.Errorf("start docker container: %w", err)
	}

	if req.ResizeCh != nil {
		go func() {
			for {
				select {
				case size, ok := <-req.ResizeCh:
					if !ok {
						return
					}
					_, _ = r.client.ContainerResize(ctx, containerID, client.ContainerResizeOptions{
						Height: size.Rows,
						Width:  size.Cols,
					})
				case <-ctx.Done():
					return
				}
			}
		}()
	}

	waitResp := r.client.ContainerWait(ctx, containerID, client.ContainerWaitOptions{Condition: container.WaitConditionNotRunning})
	waitCh, waitErrCh := waitResp.Result, waitResp.Error
	var waitErr error
	select {
	case err := <-waitErrCh:
		if err != nil {
			waitErr = fmt.Errorf("wait for docker container: %w", err)
		}
	case <-waitCh:
		// Completed
	case <-ctx.Done():
		return ctx.Err()
	}

	// The container has stopped, but attachResp.Reader may still have buffered
	// output in flight (e.g. the final line printed right before exit). Wait
	// for the copy goroutine to drain it before the deferred attachResp.Close()
	// tears down the stream out from under it, otherwise trailing output is lost.
	select {
	case <-stdoutDone:
	case <-time.After(2 * time.Second):
	case <-ctx.Done():
	}

	return waitErr
}

// maxCredentialReadBytes bounds a credential file read back from a session directory.
const maxCredentialReadBytes = 1 << 20

// readRegular reads a file the sandboxed process could have modified. A process inside the
// container controls these directories, so it can replace a credential file, or a directory above
// it, with a symlink to a host file; reading through it would hand that host file's content to the
// caller as a "refreshed credential". Only plain files up to maxCredentialReadBytes are read.
func readRegular(root *os.Root, name string) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", name)
	}
	if info.Size() > maxCredentialReadBytes {
		return nil, fmt.Errorf("%s exceeds %d bytes", name, maxCredentialReadBytes)
	}
	return root.ReadFile(name)
}

// readOnlyMounts turns req.ReadOnlyMounts into read-only bind mounts, in a stable order.
func readOnlyMounts(req sandbox.CommandRequest) []mount.Mount {
	targets := make([]string, 0, len(req.ReadOnlyMounts))
	for target := range req.ReadOnlyMounts {
		targets = append(targets, target)
	}
	sort.Strings(targets)
	out := make([]mount.Mount, 0, len(targets))
	for _, target := range targets {
		out = append(out, mount.Mount{Type: mount.TypeBind, Source: req.ReadOnlyMounts[target], Target: target, ReadOnly: true})
	}
	return out
}

func (r *Runtime) buildLabels(req sandbox.CommandRequest) map[string]string {
	labels := map[string]string{
		LabelApp:       "aicli",
		LabelSandbox:   "true",
		LabelManagedBy: "true",
		LabelCreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if req.TaskID != "" {
		labels[LabelTaskID] = req.TaskID
	}
	if req.LeaseID != "" {
		labels[LabelLease] = req.LeaseID
	}
	return labels
}

// PruneOrphaned removes sandbox containers aicli left behind (a crash between create and remove).
// A container is removed only if it carries LabelSandbox or LabelManagedBy, is stopped for good
// (exited, dead, or created but never started: never running, restarting, paused or being
// removed), and stopped at least minAge ago. The age counts from when it stopped, not from when it
// was created, so the container of a long run that just finished is not taken from under the Run
// that is still reading its logs. Nothing else on the host is touched.
//
// It returns how many containers it removed.
func (r *Runtime) PruneOrphaned(ctx context.Context, minAge time.Duration) (int, error) {
	return r.pruneOrphaned(ctx, minAge)
}

// pruneOrphaned is PruneOrphaned limited to the containers that also carry every label of only
// ("name=value"), so that a test does not remove containers of other runs on the same daemon.
func (r *Runtime) pruneOrphaned(ctx context.Context, minAge time.Duration, only ...string) (int, error) {
	list, err := r.client.ContainerList(ctx, client.ContainerListOptions{
		All:     true,
		Filters: make(client.Filters).Add("label", append([]string{LabelSandbox + "=true"}, only...)...),
	})
	if err != nil {
		return 0, fmt.Errorf("list containers for pruning: %w", err)
	}
	// Containers created by another label set (LabelManagedBy only) are rare but allowed.
	managed, err := r.client.ContainerList(ctx, client.ContainerListOptions{
		All:     true,
		Filters: make(client.Filters).Add("label", append([]string{LabelManagedBy + "=true"}, only...)...),
	})
	if err != nil {
		return 0, fmt.Errorf("list containers for pruning: %w", err)
	}

	now := time.Now()
	seen := map[string]bool{}
	pruned := 0
	for _, c := range append(list.Items, managed.Items...) {
		if seen[c.ID] {
			continue
		}
		seen[c.ID] = true
		if err := ctx.Err(); err != nil {
			return pruned, err
		}
		if !orphanState(c.State) {
			continue
		}
		stopped := time.Unix(c.Created, 0)
		if c.State != container.StateCreated {
			info, err := r.client.ContainerInspect(ctx, c.ID, client.ContainerInspectOptions{})
			if err != nil {
				continue // gone already, or not readable: leave it
			}
			if info.Container.State != nil {
				if t, err := time.Parse(time.RFC3339Nano, info.Container.State.FinishedAt); err == nil && t.After(stopped) {
					stopped = t
				}
			}
		}
		if now.Sub(stopped) < minAge {
			continue
		}
		if _, err := r.client.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{Force: true}); err == nil {
			pruned++
		}
	}
	return pruned, nil
}

// orphanState reports whether a container in this state can be an orphan: it is not doing, and
// will not resume, any work.
func orphanState(state container.ContainerState) bool {
	switch state {
	case container.StateExited, container.StateDead, container.StateCreated:
		return true
	}
	return false
}

// containerWorkDir returns the container working directory for a request's WorkDir: the
// workspace itself when empty, otherwise a directory inside /workspace.
func containerWorkDir(workDir string) (string, error) {
	if workDir == "" || workDir == sandbox.WorkspaceDir {
		return sandbox.WorkspaceDir, nil
	}
	if !strings.HasPrefix(workDir, sandbox.WorkspaceDir+"/") {
		return "", fmt.Errorf("docker: work directory %q is outside %s", workDir, sandbox.WorkspaceDir)
	}
	return workDir, nil
}

// writeStdin writes data to a container's attached stdin and then half-closes the connection,
// so the process reads EOF after the last byte. Errors are ignored on purpose: the process may
// exit without reading its input, and the run's outcome is decided by its exit status.
func writeStdin(conn net.Conn, src io.Reader) {
	_, _ = io.Copy(conn, src)
	if cw, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

// BinaryIdentity implements sandbox.BinaryResolver. Inside a container the program a command
// resolves to is fixed by the image, so the identity is the image's content ID: a rebuilt or
// re-tagged image is a new identity, an unchanged one is cached.
func (r *Runtime) BinaryIdentity(ctx context.Context, req sandbox.CommandRequest, command string) (string, error) {
	image := r.resolveImage(req.Image)
	res, err := r.client.ImageInspect(ctx, image)
	if err != nil {
		return "", fmt.Errorf("inspect docker image %q: %w", image, err)
	}
	return "docker:" + res.ID + ":" + command, nil
}
