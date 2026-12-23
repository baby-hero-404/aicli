package conversation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"strconv"

	"github.com/baby-hero-404/aicli/run/stream"
)

// Meta keys of the token counts on the event that ends a turn. Where a CLI only tells the running total of
// its session, that total is kept as well, for the next turn to take off its own. metaSession tells sessions
// apart without giving away the CLI's ID.
const (
	metaInput         = "input_tokens"
	metaOutput        = "output_tokens"
	metaTotal         = "total_tokens"
	metaSessionInput  = "session_input_tokens"
	metaSessionOutput = "session_output_tokens"
	metaSession       = "session_key"
)

// turnUsage is what the CLI said about the tokens of a turn.
type turnUsage struct {
	tokens    map[string]string
	ofSession bool // the counts are the running total of the session
	resumed   bool // the session has earlier turns
	sessionID string
}

func (u *turnUsage) take(meta map[string]string) {
	u.tokens, u.ofSession = map[string]string{}, meta[stream.MetaUsageScope] == stream.UsageCumulative
	for _, k := range []string{metaInput, metaOutput, metaTotal} {
		if v, ok := meta[k]; ok {
			u.tokens[k] = v
		}
	}
}

// usageMeta returns the counts to store with the end of a turn. A resumed turn whose own share cannot be
// told, because the total before it is not known, gets none: no number is better than a wrong one. Turns
// that ended without a count are part of the next one.
func (s *Service) usageMeta(ctx context.Context, conversationID string, u turnUsage) map[string]string {
	if !u.ofSession {
		return u.tokens
	}
	in, inErr := strconv.ParseInt(u.tokens[metaInput], 10, 64)
	out, outErr := strconv.ParseInt(u.tokens[metaOutput], 10, 64)
	if inErr != nil || outErr != nil {
		return nil
	}
	meta := map[string]string{}
	if !u.resumed {
		maps.Copy(meta, u.tokens)
	}
	if u.sessionID == "" {
		return meta
	}
	key := sha256.Sum256([]byte(conversationID + "\x00" + u.sessionID))
	session := hex.EncodeToString(key[:8])
	meta[metaSession], meta[metaSessionInput], meta[metaSessionOutput] = session, u.tokens[metaInput], u.tokens[metaOutput]
	if !u.resumed {
		return meta
	}
	oldIn, oldOut, ok, err := s.sessionTotal(ctx, conversationID, session)
	if err != nil {
		s.logger(ctx).Warn("conversation: the tokens of a turn are not known", "conversation_id", conversationID, "err", err)
	}
	if err != nil || !ok || oldIn > in || oldOut > out {
		return meta
	}
	in, out = in-oldIn, out-oldOut
	meta[metaInput], meta[metaOutput], meta[metaTotal] = strconv.FormatInt(in, 10), strconv.FormatInt(out, 10), strconv.FormatInt(in+out, 10)
	return meta
}

// sessionTotal returns the last running total that was stored for a session.
func (s *Service) sessionTotal(ctx context.Context, conversationID, session string) (in, out int64, ok bool, err error) {
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer stop()
	var last map[string]string
	for after := int64(0); ; {
		page, err := s.cfg.Store.ListEvents(ctx, conversationID, after, catchUpPage)
		if err != nil {
			return 0, 0, false, fmt.Errorf("conversation: read the history: %w", err)
		}
		for _, e := range page {
			after = e.Seq
			if e.Meta[metaSession] == session {
				last = e.Meta
			}
		}
		if len(page) < catchUpPage {
			break
		}
	}
	in, inErr := strconv.ParseInt(last[metaSessionInput], 10, 64)
	out, outErr := strconv.ParseInt(last[metaSessionOutput], 10, 64)
	return in, out, inErr == nil && outErr == nil, nil
}
