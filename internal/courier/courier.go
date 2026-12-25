// Package courier takes alerts out of the ledger and delivers them.
package courier

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/kasidit-wansudon/uptime-sentinel/internal/ledger"
	"github.com/kasidit-wansudon/uptime-sentinel/internal/settings"
)

// Pace keeps below the 20 messages per minute after which DingTalk blocks a robot.
const Pace = 3500 * time.Millisecond

type Send func(ctx context.Context, text string) error

// Channels returns the configured ones by name.
func Channels(a settings.Alerts) map[string]Send {
	m := map[string]Send{}
	if a.Slack != nil {
		m["slack"] = Slack(a.Slack.WebhookURL)
	}
	if a.DingTalk != nil {
		m["dingtalk"] = DingTalk(a.DingTalk.WebhookURL, a.DingTalk.Secret)
	}
	return m
}

// Deliver works for one channel until ctx ends. It looks when woken and every
// few seconds, as alerts can become due without a new event.
func Deliver(ctx context.Context, l *ledger.Ledger, channel string, send Send, wake <-chan struct{}, log *slog.Logger) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		sent, err := one(ctx, l, channel, send)
		if err != nil && ctx.Err() == nil {
			log.Error("alert not delivered", "channel", channel, "error", err)
		}
		if sent {
			select {
			case <-ctx.Done():
				return
			case <-time.After(Pace):
			}
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-tick.C:
		}
	}
}

// one tries to deliver the next alert. tried is false if none is due.
func one(ctx context.Context, l *ledger.Ledger, channel string, send Send) (tried bool, err error) {
	a, err := l.Claim(ctx, channel, time.Now())
	if a == nil || err != nil {
		return false, err
	}
	limited, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	failure := send(limited, Text(*a))
	// Also when we are being stopped: a delivered message must be written down.
	return true, errors.Join(failure, l.Settle(context.WithoutCancel(ctx), a.ID, time.Now(), failure))
}

// Text is complete in itself: the reader may not have got the message before.
func Text(a ledger.Alert) string {
	at := a.Started.Format("2006-01-02 15:04:05 UTC")
	if a.Kind == "down" {
		return fmt.Sprintf("%s is down since %s\n%s\n%s", a.Service, at, a.Cause, a.Target)
	}
	return fmt.Sprintf("%s is up again. It was down for %v, from %s\n%s", a.Service, a.Resolved.Sub(a.Started).Round(time.Second), at, a.Cause)
}

// Slack: https://docs.slack.dev/messaging/sending-messages-using-incoming-webhooks
func Slack(address string) Send {
	escape := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return func(ctx context.Context, text string) error {
		_, err := post(ctx, address, map[string]string{"text": escape.Replace(text)})
		return err
	}
}

// DingTalk: https://open.dingtalk.com/document/robots/custom-robot-access
func DingTalk(address, secret string) Send {
	return func(ctx context.Context, text string) error {
		target, err := url.Parse(address)
		if err != nil {
			return errors.New("the webhook address is not valid")
		}
		if secret != "" {
			ms := strconv.FormatInt(time.Now().UnixMilli(), 10)
			h := hmac.New(sha256.New, []byte(secret))
			h.Write([]byte(ms + "\n" + secret))
			q := target.Query()
			q.Set("timestamp", ms)
			q.Set("sign", base64.StdEncoding.EncodeToString(h.Sum(nil)))
			target.RawQuery = q.Encode()
		}
		answer, err := post(ctx, target.String(), map[string]any{"msgtype": "text", "text": map[string]string{"content": text}})
		if err != nil {
			return err
		}
		// Refusals come with the status 200 as well.
		result := struct {
			Code int    `json:"errcode"`
			Text string `json:"errmsg"`
		}{Code: -1}
		if err := json.Unmarshal(answer, &result); err != nil || result.Code != 0 {
			return fmt.Errorf("dingtalk refused: %d %s", result.Code, result.Text)
		}
		return nil
	}
}

// Webhooks do not redirect. Whatever answers there, for example a login page
// with the status 200, has not delivered the message.
var client = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func post(ctx context.Context, address string, message any) ([]byte, error) {
	body, err := json.Marshal(message)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("the webhook address is not valid")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err // without the address, which is a secret
		}
		return nil, err
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err == nil && resp.StatusCode != http.StatusOK {
		err = fmt.Errorf("status %d: %.100q", resp.StatusCode, answer)
	}
	return answer, err
}
