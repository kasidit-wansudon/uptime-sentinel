// Package settings reads config.yaml.
package settings

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"time"

	"go.yaml.in/yaml/v3"
)

type Settings struct {
	Interval      time.Duration `yaml:"interval"`
	Failures      int           `yaml:"failures"`
	AlertCooldown time.Duration `yaml:"alert_cooldown"`
	KeepChecks    time.Duration `yaml:"keep_checks"`
	Services      []Service     `yaml:"services"`
	Alerts        Alerts        `yaml:"alerts"`
}

type Service struct {
	Name         string        `yaml:"name"`
	Type         string        `yaml:"type"` // http (default) or tcp
	URL          string        `yaml:"url"`
	Method       string        `yaml:"method"`
	ExpectStatus int           `yaml:"expect_status"`
	Host         string        `yaml:"host"`
	Interval     time.Duration `yaml:"interval"`
	Timeout      time.Duration `yaml:"timeout"`
	Failures     int           `yaml:"failures"`
	Alerts       []string      `yaml:"alerts"`
}

// Target is what may be shown to everybody who can open the dashboard, so it has
// neither a password nor the query of the URL.
func (s Service) Target() string {
	if s.Type == "tcp" {
		return s.Host
	}
	u, err := url.Parse(s.URL)
	if err != nil {
		return ""
	}
	u.User, u.RawQuery, u.Fragment = nil, "", ""
	return u.String()
}

type Alerts struct {
	Slack    *Slack    `yaml:"slack"`
	DingTalk *DingTalk `yaml:"dingtalk"`
}

type Slack struct {
	WebhookURL string `yaml:"webhook_url"`
}

type DingTalk struct {
	WebhookURL string `yaml:"webhook_url"`
	Secret     string `yaml:"secret"`
}

func Load(path string) (*Settings, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	s, err := Parse(raw, os.Getenv)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

var variable = regexp.MustCompile(`\$\{\w+\}`)

func Parse(raw []byte, getenv func(string) string) (*Settings, error) {
	c := &Settings{Interval: time.Minute, Failures: 2, AlertCooldown: 10 * time.Minute, KeepChecks: 30 * 24 * time.Hour}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(c); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}

	var problems []error
	problem := func(format string, args ...any) { problems = append(problems, fmt.Errorf(format, args...)) }
	// ${NAME} works where secrets are: in addresses and in the DingTalk secret.
	fill := func(where string, field *string) {
		*field = variable.ReplaceAllStringFunc(*field, func(m string) string {
			name := m[2 : len(m)-1]
			v := getenv(name)
			if v == "" {
				problem("%s: the environment variable %s is not set", where, name)
			}
			return v
		})
	}
	channels := map[string]bool{}
	webhook := func(name string, address *string) {
		channels[name] = true
		fill(name, address)
		if !webAddress(*address) {
			problem("%s: webhook_url is not a web address", name)
		}
	}
	if s := c.Alerts.Slack; s != nil {
		webhook("slack", &s.WebhookURL)
	}
	if d := c.Alerts.DingTalk; d != nil {
		webhook("dingtalk", &d.WebhookURL)
		fill("dingtalk", &d.Secret)
	}
	if c.AlertCooldown < 0 || c.KeepChecks < 24*time.Hour {
		problem("alert_cooldown must not be negative, keep_checks must be at least 24h")
	}
	if len(c.Services) == 0 {
		problem("there are no services")
	}

	names := map[string]bool{}
	for i := range c.Services {
		s := &c.Services[i]
		where := fmt.Sprintf("service %d (%s)", i+1, s.Name)
		if s.Name == "" || names[s.Name] {
			problem("%s: every service needs a name of its own", where)
		}
		names[s.Name] = true
		if s.Type == "" {
			s.Type = "http"
		}
		if s.Method == "" {
			s.Method = http.MethodGet
		}
		if s.ExpectStatus == 0 {
			s.ExpectStatus = http.StatusOK
		}
		if s.Interval == 0 {
			s.Interval = c.Interval
		}
		if s.Timeout == 0 {
			s.Timeout = min(10*time.Second, s.Interval)
		}
		if s.Failures == 0 {
			s.Failures = c.Failures
		}
		if s.Interval < time.Second || s.Timeout <= 0 || s.Timeout > s.Interval || s.Failures < 1 {
			problem("%s: needs interval >= 1s, timeout <= interval and failures >= 1", where)
		}
		fill(where, &s.URL)
		switch s.Type {
		case "http":
			if s.Host != "" || !webAddress(s.URL) {
				problem("%s: needs a url with http:// or https://, and no host", where)
			}
			if s.Method != http.MethodGet && s.Method != http.MethodHead {
				problem("%s: method must be GET or HEAD, a check must not change anything", where)
			}
		case "tcp":
			if _, port, err := net.SplitHostPort(s.Host); s.URL != "" || err != nil || port == "" {
				problem("%s: needs a host as name:port, and no url", where)
			}
		default:
			problem("%s: type must be http or tcp", where)
		}
		for _, a := range s.Alerts {
			if !channels[a] {
				problem("%s: %q is not configured under alerts", where, a)
			}
		}
		slices.Sort(s.Alerts)
		s.Alerts = slices.Compact(s.Alerts)
	}
	return c, errors.Join(problems...)
}

func webAddress(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Host != "" && (u.Scheme == "http" || u.Scheme == "https")
}
