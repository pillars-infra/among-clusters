package edgenode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// notifier posts what an operator should act on to a chat webhook. It never
// holds up the relay: messages wait in a short queue and are dropped when full.
type notifier struct {
	url     string // carries its own credential, so it must not reach a log
	chinese bool
	console string
	client  *http.Client
	retry   time.Duration
	failed  func(error)
	queue   chan notice

	mu   sync.Mutex
	sent map[string]time.Time
}

type notice struct {
	Text  string `json:"text"` // what Slack and compatible services show
	Event Event  `json:"event"`
}

const repeatAfter = 10 * time.Minute

func newNotifier(address, language, console string, failed func(error)) (*notifier, error) {
	parsed, err := url.Parse(address)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return nil, errors.New("the notification address must start with https:// or http://") // without repeating it
	}
	if language != "" && language != "en" && language != "zh" {
		return nil, errors.New("the notification language must be en or zh")
	}
	return &notifier{url: address, chinese: language == "zh", console: console, retry: 2 * time.Second, failed: failed,
		client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		queue:  make(chan notice, 64), sent: map[string]time.Time{}}, nil
}

// text returns nothing for events that need nobody's attention.
func (n *notifier) text(event Event) string {
	clean := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace // no links or mentions from names
	node, share, actor, detail := clean(event.Node), clean(event.Share), clean(event.Actor), clean(event.Detail)
	say := func(en, zh string, values ...any) string {
		if n.chinese {
			return fmt.Sprintf(zh, values...)
		}
		return fmt.Sprintf(en, values...)
	}
	var text string
	switch event.Action {
	case "share-requested":
		text = say("%s asks to share %s (%s). Nobody can use it until you approve.", "%s 请求分享 %s（%s）。你批准之前，谁都用不了。", node, share, detail)
		if service := SensitiveService(event.Detail); service != "" {
			text += say(" This port is usually %s: approving may hand over the whole computer.", " 这个端口通常是远程控制（%s），批准后对方可能交出整台电脑。", service)
		}
	case "approval-ending":
		text = say("Access to %[2]s on %[1]s ends at %[3]s. Extend it if people still need it.", "%s 上的 %s 将在 %s 到期。还有人要用的话，请延长。", node, share, detail)
	case "login-refused":
		text = say("%s tried to open %s on %s but is not on the list. Invite this address if that is right.", "%s 想打开 %s（在 %s 上），但不在名单里。如果应该让对方看，请用这个邮箱邀请。", actor, share, node)
	case "link-refused":
		text = say("Blocked: another browser tried %[1]s's link to %[3]s on %[2]s. If %[1]s changed device, make a new link.", "已拦下：有人用另一个浏览器打开 %s 的链接（%s 上的 %s）。如果是本人换了设备，请换一条新链接。", actor, node, share)
	case "page-reported":
		text = say("Someone reported the public page %[2]s on %[1]s (%[3]s). Look at it, and take the permission back if it is harmful.", "有人举报了 %s 上公开的网页 %s（%s）。请看一下，有害的话收回它的公开权限。", node, share, detail)
	default:
		return ""
	}
	if n.console != "" {
		text += "\n" + n.console
	}
	return text
}

func (n *notifier) tell(event Event) {
	text := n.text(event)
	if text == "" {
		return
	}
	key := strings.Join([]string{event.Action, event.Node, event.Share, event.Actor, event.Detail}, "\x00")
	n.mu.Lock()
	for old, at := range n.sent {
		if event.At.Sub(at) >= repeatAfter {
			delete(n.sent, old)
		}
	}
	_, repeated := n.sent[key]
	if !repeated {
		n.sent[key] = event.At
	}
	n.mu.Unlock()
	if repeated {
		return
	}
	select {
	case n.queue <- notice{text, event}:
	default:
		n.failed(errors.New("too many notifications are waiting; one was dropped"))
	}
}

func (n *notifier) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case item := <-n.queue:
			body, _ := json.Marshal(item)
			var err error
			for attempt := range 3 {
				if attempt > 0 {
					select {
					case <-ctx.Done():
						return
					case <-time.After(time.Duration(attempt) * n.retry):
					}
				}
				if err = n.post(ctx, body); err == nil {
					break
				}
			}
			if err != nil {
				n.failed(err)
			}
		}
	}
}

func (n *notifier) post(ctx context.Context, body []byte) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, n.url, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid notification address")
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := n.client.Do(request)
	if err != nil {
		var failure *url.Error
		if errors.As(err, &failure) {
			err = failure.Err // the outer error repeats the address
		}
		return err
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	if response.StatusCode/100 != 2 {
		return fmt.Errorf("the notification service answered %s", response.Status)
	}
	return nil
}

// remindLead is how long before the end of an approval operators hear about it.
func remindLead(ttl time.Duration) time.Duration { return min(ttl/4, 24*time.Hour) }

// remind records each approval that is about to end, once.
func (r *Relay) remind(active map[string]Grant) {
	now := r.config.now()
	for key, grant := range active {
		if r.store.account(grant.Node) != "" {
			continue // its owner decides
		}
		if grant.RemindAt.IsZero() || now.Before(grant.RemindAt) || r.reminded[key].Equal(grant.ExpiresAt) {
			continue
		}
		r.reminded[key] = grant.ExpiresAt
		r.notify.tell(Event{At: now.UTC(), By: byRelay, Actor: "relay", Action: "approval-ending", Node: grant.Node, Share: grant.Share, Detail: grant.ExpiresAt.UTC().Format("2006-01-02 15:04 UTC")})
	}
	for key := range r.reminded {
		if _, ok := active[key]; !ok {
			delete(r.reminded, key)
		}
	}
}
