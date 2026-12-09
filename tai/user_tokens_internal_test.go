package tai

import (
	"context"
	"testing"

	taitypes "github.com/yaoapp/tai-golang/types"
	"github.com/yaoapp/yao/openapi/oauth"
)

type tokenOAuth struct{}

func (tokenOAuth) ValidateNodeToken(context.Context, string) (*oauth.NodeInfo, error) {
	return nil, nil
}
func (tokenOAuth) RefreshNodeToken(context.Context, string) (*oauth.NodeToken, error) {
	return nil, nil
}
func (tokenOAuth) MakeAccessToken(clientID, scope, subject string, expiresIn int, extra ...map[string]interface{}) (string, error) {
	return "token-" + subject, nil
}

func TestUserIdentityContextAndToken(t *testing.T) {
	if _, ok := UserIdentityFrom(context.Background()); ok {
		t.Fatal("unexpected identity")
	}
	ctx := WithUserIdentity(context.Background(), "u1", "t1")
	identity, ok := UserIdentityFrom(ctx)
	if !ok || identity.UserID != "u1" || identity.TeamID != "t1" {
		t.Fatalf("identity=%+v", identity)
	}
	a := &AuthProvider{OAuth: tokenOAuth{}}
	if _, _, err := a.IssueUserTokenContext(context.Background(), "node", nil); err == nil {
		t.Fatal("missing identity expected")
	}
	token, info, err := a.IssueUserTokenContext(ctx, "node", taitypes.Scope{taitypes.SessionAccess})
	if err != nil || token != "token-u1" || info.UserID != "u1" || info.TeamID != "t1" {
		t.Fatalf("token=%q info=%+v err=%v", token, info, err)
	}
	if _, _, err := a.IssueUserToken("node", nil); err == nil {
		t.Fatal("contextless issue expected")
	}
	if _, err := a.ValidateUserToken("x"); err == nil {
		t.Fatal("validation expected")
	}
}
