package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zalando/go-keyring"
	"gitlab.com/koushamad/tuikit/auth"
	"gitlab.com/koushamad/tuikit/clip"
	"gitlab.com/koushamad/tuikit/fsx"

	"gitlab.com/koushamad/msgtui/connectors/slack"
)

// Slack: a Slack app per workspace, made from msgtui's manifest (it asks
// for the person's own messages, not a bot's), gives two tokens: the
// user's (xoxp-) and an app-level one (xapp-) for Socket Mode. The
// workspaces are listed in ~/.config/msgtui/slack.json; the tokens are in
// the keychain ("tui").

const slackManifest = `{
  "display_information": {"name": "msgtui", "description": "Your Slack in msgtui, the terminal messenger"},
  "oauth_config": {"scopes": {"user": [
    "channels:history", "channels:read", "groups:history", "groups:read", "im:history", "im:read",
    "mpim:history", "mpim:read", "users:read", "users:read.email", "chat:write", "files:read",
    "files:write", "reactions:read", "reactions:write"]}},
  "settings": {
    "event_subscriptions": {"user_events": ["message.channels", "message.groups", "message.im", "message.mpim", "reaction_added", "reaction_removed"]},
    "socket_mode_enabled": true,
    "org_deploy_enabled": false,
    "token_rotation_enabled": false
  }
}`

type slackTeam struct {
	Team string `json:"team"`
	User string `json:"user"`
}

func slackTeamsPath() string { return filepath.Join(configDir(), "slack.json") }

func slackTeams() []slackTeam {
	var out []slackTeam
	if b, err := os.ReadFile(slackTeamsPath()); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

func slackTokens(team string) (user, app string) {
	v, err := keyring.Get("tui", "slack:"+team)
	if err != nil {
		if b, ferr := os.ReadFile(filepath.Join(configDir(), "slack-"+team+".tokens")); ferr == nil {
			v = string(b)
		}
	}
	user, app, _ = strings.Cut(strings.TrimSpace(v), " ")
	return
}

// slackConnectors: one per workspace.
func slackConnectors() []*slack.Connector {
	var out []*slack.Connector
	for _, t := range slackTeams() {
		u, a := slackTokens(t.Team)
		out = append(out, slack.New(dataDir(), t.Team, u, a))
	}
	return out
}

func loginSlack() error {
	_ = clip.Copy(slackManifest)
	fmt.Println("Link a Slack workspace")
	fmt.Println()
	fmt.Println("1. Slack's page to make an app is opening. Choose \"From a manifest\", the workspace,")
	fmt.Println("   then paste the manifest (it is on your clipboard), and Create.")
	fmt.Println("2. Install App > Install to Workspace > Allow. Copy the \"User OAuth Token\" (xoxp-...).")
	fmt.Println("3. Basic Information > App-Level Tokens > Generate: any name, scope connections:write.")
	fmt.Println("   Copy the token (xapp-...).")
	fmt.Println()
	if !auth.OpenURL("https://api.slack.com/apps?new_app=1") {
		fmt.Println("Open https://api.slack.com/apps?new_app=1")
	}
	fmt.Print("User OAuth Token (xoxp-..., hidden): ")
	user, err := readSecret()
	fmt.Println()
	if err != nil {
		return err
	}
	fmt.Print("App-Level Token (xapp-..., hidden): ")
	app, err := readSecret()
	fmt.Println()
	if err != nil {
		return err
	}
	if !strings.HasPrefix(user, "xoxp-") || !strings.HasPrefix(app, "xapp-") {
		return errors.New("the first token starts with xoxp-, the second with xapp-")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	team, name, err := slack.Check(ctx, user, app)
	if err != nil {
		return fmt.Errorf("Slack did not take the tokens: %v", err)
	}
	if err := keyring.Set("tui", "slack:"+team, user+" "+app); err != nil {
		if err := fsx.WriteFileAtomic(filepath.Join(configDir(), "slack-"+team+".tokens"), []byte(user+" "+app+"\n"), 0o600); err != nil {
			return err
		}
	}
	teams := slackTeams()
	found := false
	for i := range teams {
		if teams[i].Team == team {
			teams[i].User, found = name, true
		}
	}
	if !found {
		teams = append(teams, slackTeam{Team: team, User: name})
	}
	b, _ := json.MarshalIndent(teams, "", "  ")
	if err := os.MkdirAll(configDir(), 0o700); err != nil {
		return err
	}
	if err := fsx.WriteFileAtomic(slackTeamsPath(), b, 0o600); err != nil {
		return err
	}
	fmt.Printf("Linked Slack: %s as %s. msgtui shows its conversations now (restart msgtui serve if it runs).\n", team, name)
	return nil
}
