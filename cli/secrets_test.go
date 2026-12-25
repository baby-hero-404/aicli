package cli_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/baby-hero-404/aicli/cli"
	"github.com/baby-hero-404/aicli/cli/agy"
	"github.com/baby-hero-404/aicli/cli/claude"
	"github.com/baby-hero-404/aicli/cli/codex"
	"github.com/baby-hero-404/aicli/run"
)

// The fields are those of real logins of claude 2.1.357, codex 0.180.0 and agy 1.6.3 (2026-12-24); every
// value is made up.
func TestLoginSecretsAreRecognized(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("Ab1_-", 8)
	jwt := "eyJ" + long + "." + long + "." + long
	for name, tt := range map[string]struct {
		adapter cli.Adapter
		file    string
		content string
		secrets []string
	}{
		"claude": {claude.Adapter{}, ".claude/.credentials.json", `{"claudeAiOauth":{"accessToken":"A","refreshToken":"B","expiresAt":1,"refreshTokenExpiresAt":2,
			"scopes":["user:inference","user:profile"],"subscriptionType":"max","subscriptionTypeSource":"x","rateLimitTier":"y","accountUuid":"u","organizationUuid":"o"}}`,
			[]string{"sk-ant-oat01-" + long, "sk-ant-ort01-" + long}},
		"codex": {codex.Adapter{}, ".codex/auth.json", `{"auth_mode":"chatgpt","OPENAI_API_KEY":null,"last_refresh":"2026-01-02T03:04:05Z","tokens":{"access_token":"A","refresh_token":"B",
			"id_token":"C","account_id":"i","login_owner_id":"j","oauth_provenance":{"client_id":"app_x","issuer":"https://example.com"}}}`,
			[]string{jwt, "rt_" + long + "." + long, jwt + "x"}},
		"codex with an API key": {codex.Adapter{}, ".codex/auth.json", `{"OPENAI_API_KEY":"A"}`, []string{"sk-proj-" + long}},
		"agy": {agy.Adapter{}, ".gemini/antigravity-cli/antigravity-oauth-token", `{"auth_method":"consumer","id_token_email":"someone@example.com","tier_display_name":"Pro plan","unified":true,
			"token":{"access_token":"A","refresh_token":"B","token_type":"Bearer","expiry":"2026-01-02T03:04:05Z"}}`,
			[]string{"ya29." + long, "1//0" + long}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			content := tt.content
			for i, s := range tt.secrets {
				content = strings.Replace(content, `"`+string(rune('A'+i))+`"`, `"`+s+`"`, 1)
			}
			got, ok := tt.adapter.(cli.SecretDescriber).LoginSecrets(tt.file, []byte(content))
			slices.Sort(got)
			want := slices.Sorted(slices.Values(tt.secrets))
			if !ok || !slices.Equal(got, want) {
				t.Errorf("secrets = %q, %v; want %q", got, ok, want)
			}
			if !cli.SecretsCovered(tt.adapter, map[string]string{tt.file: content}, nil) {
				t.Error("the login is not covered")
			}
			// Long after the login is gone, its tokens are found in what somebody wrote.
			s := &run.Scrubber{}
			s.AddFormats(cli.SecretFormats(tt.adapter)...)
			for _, secret := range tt.secrets {
				if text := s.Scrub("the token is '" + secret + "', keep it"); text != "the token is '[REDACTED]', keep it" {
					t.Errorf("%q", text)
				}
			}

			// Whatever nobody knew when this was written keeps the login from being covered.
			for what, unknown := range map[string]string{
				"a token in a new format": strings.Replace(content, tt.secrets[0], "v2:"+long, 1),
				"a new field":             strings.Replace(content, "{", `{"new_field":"`+long+`",`, 1),
				"not JSON":                "token=" + long,
			} {
				if cli.SecretsCovered(tt.adapter, map[string]string{tt.file: unknown}, nil) {
					t.Errorf("%s counts as covered", what)
				}
			}
		})
	}
}
