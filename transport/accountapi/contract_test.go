package accountapi

import (
	"testing"
	"time"

	"github.com/baby-hero-404/aicli/account"
	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/discovery"
	"github.com/baby-hero-404/aicli/model"
	"github.com/baby-hero-404/aicli/transport/internal/contracttest"
)

// The files are what the TypeScript client is tested with (web/src/contract.test.ts).
func TestAnswersMatchTheExamples(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	owner := account.Subject{UserID: "alice", Groups: []string{"team"}, IsAdmin: true}
	full := account.Account{
		ID: "codex-1", Label: "Team login", Provider: "cli:codex", Profile: "codex", Scope: account.ScopeGroup, Groups: []string{"team"}, Priority: 10,
		Owner: "alice", Models: []string{"big-2"}, ActiveLeases: 1, CooldownUntil: at.Add(time.Hour), ModelCooldowns: map[string]time.Time{"big-2": at.Add(time.Hour)},
		GroupCooldowns: map[string]time.Time{"big models": at.Add(time.Hour), "over": at},
	}
	accounts := []accountView{view(full, owner, at, "files")}
	for _, a := range []account.Account{
		{ID: "ok"}, {ID: "busy", MaxConcurrent: 1, ActiveLeases: 1}, {ID: "auth", AuthInvalid: true}, {ID: "uncertain", Uncertain: true},
		{ID: "disabled", Disabled: true}, {ID: "corrupt", Corrupt: true},
	} {
		accounts = append(accounts, view(a, owner, at, "apiKey"))
	}
	entry := model.Entry{
		ID: "big-2", Name: "Big 2", Aliases: []string{"big"}, Efforts: model.Observe([]string{"low", "xhigh"}), DefaultEffort: model.Observe("low"),
		ContextWindow: model.Observe(int64(200000)), InputTypes: model.Observe([]string{"text", "image"}),
	}
	small := model.Entry{ID: "small-1"}
	catalog := discovery.Catalog{
		Login: discovery.Login{CLI: "codex", Domain: "cli:codex", AccountID: "codex-1"}, Version: "1.2.3", Source: model.SourceLive,
		LiveAt: at, ExpiresAt: at.Add(time.Hour), Stale: true, AliasOnly: true, LastAttempt: at, LastError: cli.ModelProbeTimeout,
		Models: []discovery.CatalogModel{
			{Entry: entry, Class: &model.Class{Canonical: "vendor/big", Tier: "high"}, Efforts: map[model.Effort]string{model.EffortHigh: "xhigh"}, MovedAliases: []string{"big"}},
			{Entry: small, Restricted: true},
			{Entry: model.Entry{ID: "dear-1"}, OnlyNamed: true},
		},
		Weak: &discovery.Observation{At: at, Listing: model.Listing{Source: model.SourceBundled, Models: []model.Entry{entry}}},
	}

	contracttest.JSON(t, map[string]any{
		"accounts.json": accountList{Items: accounts, Subject: subjectView{UserID: "alice", Groups: []string{"team"}, IsAdmin: true}, Policy: policyView{AllowUserPublish: true}},
		"catalogs.json": catalogList{Items: []catalogView{toCatalogView(catalog, true)}, Simulated: true},
		"providers.json": providerList{Items: []providerView{{
			Provider: "cli:codex", Label: "Codex", Profiles: []string{"codex", "codex_notools"}, Methods: methodsView{PTY: true, Import: true, APIKey: true},
			SignInHosts: []string{"auth.example.com"}, CredentialFiles: []string{".codex/auth.json"}, Models: []string{"big-2"}, Efforts: []string{"low", "xhigh"},
		}}},
	})
}
