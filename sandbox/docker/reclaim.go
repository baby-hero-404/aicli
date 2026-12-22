package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/moby/moby/client"

	"github.com/baby-hero-404/aicli/sandbox"
)

const (
	// stagingPrefix starts the name of every private directory that credential files are staged in.
	stagingPrefix = "aicli-cred-"
	// stagingRecordName is the file in it that says whose they are. It sits at the top of the
	// directory, and only directories below that are ever mounted, so no sandbox can reach it.
	stagingRecordName = "lease.json"
)

// stagingRecord says which lease a staging directory belongs to and where each credential file is
// on the host: in the directory, or in a session directory mounted over the same path.
type stagingRecord struct {
	Lease string                `json:"lease"`
	Files map[string]stagedFile `json:"files"` // by container path
}

// stagedFile is a credential file on the host: Name in Dir, which was mounted or holds what was. The
// sandboxed process could change everything below Dir, also into links to other host files, so both
// methods stay inside it.
type stagedFile struct {
	Dir  string `json:"dir"`
	Name string `json:"name"`
}

func (f stagedFile) read() ([]byte, error) {
	root, err := os.OpenRoot(f.Dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return readRegular(root, f.Name)
}

func (f stagedFile) remove() error {
	root, err := os.OpenRoot(f.Dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.Remove(f.Name)
}

func writeStagingRecord(dir, leaseID string, files map[string]stagedFile) error {
	if leaseID == "" {
		return nil
	}
	b, err := json.Marshal(stagingRecord{Lease: leaseID, Files: files})
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, stagingRecordName), b, 0o600)
	}
	if err != nil {
		return fmt.Errorf("record the credential staging dir: %w", err)
	}
	return nil
}

// staged returns the staging directories recorded for leaseID. A directory whose record cannot be
// read is someone else's or was never finished, so no container was started on it.
func staged(leaseID string) (map[string]stagingRecord, error) {
	dirs, err := filepath.Glob(filepath.Join(os.TempDir(), stagingPrefix+"*"))
	if err != nil {
		return nil, fmt.Errorf("find credential staging dirs: %w", err)
	}
	out := map[string]stagingRecord{}
	for _, dir := range dirs {
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			continue
		}
		b, err := stagedFile{Dir: dir, Name: stagingRecordName}.read()
		if err != nil {
			continue
		}
		var rec stagingRecord
		if json.Unmarshal(b, &rec) == nil && rec.Lease == leaseID {
			out[dir] = rec
		}
	}
	return out, nil
}

// Holder implements sandbox.Reclaimer: the containers are on the daemon and the staged files on
// this machine, so both must match.
func (r *Runtime) Holder(ctx context.Context) (sandbox.Holder, error) {
	r.holderMu.Lock()
	defer r.holderMu.Unlock()
	if r.holder != (sandbox.Holder{}) {
		return r.holder, nil
	}
	machine, err := os.Hostname()
	if err != nil {
		return sandbox.Holder{}, fmt.Errorf("docker: machine name: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, inspectTimeout)
	defer cancel()
	res, err := r.client.Info(ctx, client.InfoOptions{})
	if err != nil {
		return sandbox.Holder{}, fmt.Errorf("docker: identify the daemon: %w", err)
	}
	if machine == "" || res.Info.ID == "" {
		return sandbox.Holder{}, errors.New("docker: the machine or the daemon has no identity")
	}
	r.holder = sandbox.Holder{Machine: machine, Runtime: "docker/" + res.Info.ID}
	return r.holder, nil
}

// Reclaim implements sandbox.Reclaimer.
func (r *Runtime) Reclaim(ctx context.Context, leaseID string) (map[string]string, error) {
	if leaseID == "" {
		return nil, errors.New("docker: reclaim needs a lease ID")
	}
	list, err := r.client.ContainerList(ctx, client.ContainerListOptions{
		All: true, Filters: make(client.Filters).Add("label", LabelLease+"="+leaseID),
	})
	if err != nil {
		return nil, fmt.Errorf("%w: list its containers: %w", sandbox.ErrNotStopped, err)
	}
	for _, c := range list.Items {
		if !orphanState(c.State) {
			r.stopContainer(c.ID, sandbox.DefaultKillGrace)
			if !r.confirmStopped(c.ID) {
				return nil, fmt.Errorf("%w: container %s", sandbox.ErrNotStopped, c.ID)
			}
		}
		// Best effort: a stopped container does no harm, and PruneOrphaned removes it later.
		_, _ = r.client.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{Force: true})
	}

	dirs, err := staged(leaseID)
	if err != nil {
		return nil, err
	}
	if len(dirs) > 1 {
		return nil, fmt.Errorf("docker: %d credential staging dirs for one lease: cannot tell which is newest", len(dirs))
	}
	files := map[string]string{}
	for _, rec := range dirs {
		for target, file := range rec.Files {
			b, err := file.read()
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("docker: read back a credential file: %w", err)
			}
			files[target] = string(b)
		}
	}
	return files, nil
}

// Discard implements sandbox.Reclaimer.
func (r *Runtime) Discard(_ context.Context, leaseID string) error {
	dirs, err := staged(leaseID)
	if err != nil {
		return err
	}
	var errs []error
	for dir, rec := range dirs {
		// The record goes last: while it exists, a failed removal can be tried again.
		for _, file := range rec.Files {
			if err := file.remove(); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
		if len(errs) == 0 {
			errs = append(errs, os.RemoveAll(dir))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("docker: remove staged credentials: %w", err)
	}
	return nil
}
