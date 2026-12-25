package settings

import (
	"os"
	"strings"
	"testing"
	"time"
)

func env(name string) string {
	return map[string]string{"HOOK": "https://hooks.example.com/T0/x$y", "KEY": "SEC1", "PASS": "p%23w"}[name]
}

func TestExample(t *testing.T) {
	raw, err := os.ReadFile("../../config.yaml.example")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Parse(raw, env)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Services) != 2 || s.Services[0].Type != "http" || s.Services[0].Method != "GET" || s.Services[0].ExpectStatus != 200 {
		t.Errorf("%+v", s)
	}
}

func TestVariablesAndDefaults(t *testing.T) {
	s, err := Parse([]byte(`
interval: 30s
services:
  - {name: a, url: "https://u:${PASS}@a.test/x?token=${KEY}&price=$5", alerts: [slack, dingtalk, slack]}
  - {name: b, type: tcp, host: "b:1", interval: 5s}
alerts:
  slack: {webhook_url: "${HOOK}"}
  dingtalk: {webhook_url: "https://d.test/?access_token=1", secret: "${KEY}"}
`), env)
	if err != nil {
		t.Fatal(err)
	}
	a, b := s.Services[0], s.Services[1]
	if a.URL != "https://u:p%23w@a.test/x?token=SEC1&price=$5" || s.Alerts.Slack.WebhookURL != env("HOOK") || s.Alerts.DingTalk.Secret != "SEC1" {
		t.Errorf("%+v %+v", a, s.Alerts)
	}
	if a.Target() != "https://a.test/x" || b.Target() != "b:1" {
		t.Errorf("the dashboard would show %q and %q", a.Target(), b.Target())
	}
	if a.Timeout != 10*time.Second || b.Timeout != 5*time.Second || a.Interval != 30*time.Second || a.Failures != 2 || len(a.Alerts) != 2 {
		t.Errorf("%+v %+v", a, b)
	}
}

func TestProblemsComeTogether(t *testing.T) {
	_, err := Parse([]byte(`
services:
  - {name: a, url: "https://${ONE}/"}
  - {name: a, type: tcp, host: "b"}
  - {name: c, url: "https://c.test", method: POST, alerts: [slack]}
alerts: {dingtalk: {webhook_url: "${TWO}"}}
`), env)
	if err == nil {
		t.Fatal("accepted")
	}
	for _, s := range []string{"ONE is not set", "TWO is not set", "name of its own", "name:port", "GET or HEAD", `"slack" is not configured`} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("%q is missing in:\n%v", s, err)
		}
	}
}

func TestRefused(t *testing.T) {
	for name, y := range map[string]string{
		"nothing":          ``,
		"unknown key":      `services: [{name: a, url: "https://a.test", expect: 200}]`,
		"unknown type":     `services: [{name: a, type: icmp, host: "a:1"}]`,
		"url for tcp":      `services: [{name: a, type: tcp, host: "a:1", url: "https://a.test"}]`,
		"timeout too long": `services: [{name: a, url: "https://a.test", interval: 5s, timeout: 6s}]`,
		"interval of 0.1s": `services: [{name: a, url: "https://a.test", interval: 100ms}]`,
		"keep too short":   `{keep_checks: 1h, services: [{name: a, url: "https://a.test"}]}`,
	} {
		if _, err := Parse([]byte(y), env); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
