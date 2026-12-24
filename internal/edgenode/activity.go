package edgenode

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	maxActivityFile   = 2 << 20
	maxActivityMemory = 1000
)

// Who caused an Event.
const (
	byOperator = "operator"
	byComputer = "computer"
	byVisitor  = "visitor"
	byRelay    = "relay"
)

// Event is one line of the relay's record of who did what. It never holds page
// contents, link tokens or the query part of an address.
type Event struct {
	At     time.Time `json:"at"`
	By     string    `json:"by"` // operator, computer or visitor
	Actor  string    `json:"actor"`
	Action string    `json:"action"`
	Node   string    `json:"node,omitempty"`
	Share  string    `json:"share,omitempty"`
	Detail string    `json:"detail,omitempty"`
}

// activityLog appends to one file and keeps the newest events in memory. When
// the file is full it becomes activity.old.jsonl, replacing the previous one.
type activityLog struct {
	mu      sync.Mutex
	path    string
	recent  []Event               // oldest first
	outside map[string]*allowance // by computer name
}

// allowance limits what outsiders can write, so nobody can push the record of
// earlier events out by causing many new ones.
type allowance struct {
	since time.Time
	used  int
}

const outsideEventsPerHour = 120

// admit reports whether an event caused from outside may still be recorded, and
// whether it is the last one this hour.
func (l *activityLog) admit(node string, now time.Time) (ok, last bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.outside == nil {
		l.outside = map[string]*allowance{}
	}
	current := l.outside[node]
	if current == nil || now.Sub(current.since) >= time.Hour {
		current = &allowance{since: now}
		l.outside[node] = current
	}
	current.used++
	return current.used <= outsideEventsPerHour, current.used == outsideEventsPerHour
}

func openActivity(directory string) (*activityLog, error) {
	log := &activityLog{path: filepath.Join(directory, "activity.jsonl")}
	for _, path := range []string{log.oldPath(), log.path} {
		file, err := os.Open(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		lines := bufio.NewScanner(file)
		for lines.Scan() {
			var event Event
			if json.Unmarshal(lines.Bytes(), &event) == nil { // a crash may leave half a line
				log.remember(event)
			}
		}
		err = lines.Err()
		file.Close()
		if err != nil {
			return nil, err
		}
	}
	return log, nil
}

func (l *activityLog) oldPath() string {
	return filepath.Join(filepath.Dir(l.path), "activity.old.jsonl")
}

func (l *activityLog) remember(event Event) {
	l.recent = append(l.recent, event)
	if len(l.recent) > maxActivityMemory {
		l.recent = append([]Event(nil), l.recent[len(l.recent)-maxActivityMemory*3/4:]...)
	}
}

func (l *activityLog) add(event Event) error {
	raw, err := json.Marshal(event)
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.remember(event)
	if info, statErr := os.Stat(l.path); statErr == nil && info.Size() > maxActivityFile {
		if err = os.Rename(l.path, l.oldPath()); err != nil {
			return err
		}
	}
	file, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	// The leading newline ends a line that a crash cut short.
	_, err = file.Write(append(append([]byte("\n"), raw...), '\n'))
	return errors.Join(err, file.Close())
}

// newest returns up to limit events, newest first.
func (l *activityLog) newest(limit int) []Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	events := make([]Event, 0, min(limit, len(l.recent)))
	for i := len(l.recent) - 1; i >= 0 && len(events) < limit; i-- {
		events = append(events, l.recent[i])
	}
	return events
}

func (r *Relay) record(by, actor, action, node, share, detail string) {
	if by != byOperator {
		ok, last := r.activity.admit(node, r.config.now())
		if !ok {
			return
		}
		if last {
			action, share, detail = "too-many-events", "", ""
		}
	}
	event := Event{At: r.config.now().UTC(), By: by, Actor: actor, Action: action, Node: node, Share: share, Detail: detail}
	if err := r.activity.add(event); err != nil {
		r.config.Log.Error("cannot save activity", "action", action, "error", err)
	}
	// Owners of computers connected by account open their pages themselves.
	if r.notify != nil && (event.Action != "share-requested" || r.store.account(node) == "") {
		r.notify.tell(event)
	}
}
