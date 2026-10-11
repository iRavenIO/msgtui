package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"gitlab.com/koushamad/tuikit/fsx"
)

// Hidden and ignored conversations, by key. Both are out of the usual
// tabs, have a view of their own, and are never told to anyone (susu) nor
// given to the commands assistants use. Hidden is for what is private;
// ignored is for what is noise. The window and msgtui serve share the file.

type lists struct {
	Hidden  []string `json:"hidden,omitempty"`
	Ignored []string `json:"ignored,omitempty"`
}

func listsPath() string { return filepath.Join(dataDir(), "lists.json") }

var listsCache struct {
	sync.Mutex
	mod             time.Time
	hidden, ignored map[string]bool
}

// loadLists gives the sets, read again when the file changed.
func loadLists() (hidden, ignored map[string]bool) {
	listsCache.Lock()
	defer listsCache.Unlock()
	st, err := os.Stat(listsPath())
	if err == nil && st.ModTime().Equal(listsCache.mod) && listsCache.hidden != nil {
		return listsCache.hidden, listsCache.ignored
	}
	hidden, ignored = map[string]bool{}, map[string]bool{}
	var l lists
	if b, err := os.ReadFile(listsPath()); err == nil && json.Unmarshal(b, &l) == nil {
		for _, k := range l.Hidden {
			hidden[k] = true
		}
		for _, k := range l.Ignored {
			ignored[k] = true
		}
	}
	if err == nil {
		listsCache.mod = st.ModTime()
	}
	listsCache.hidden, listsCache.ignored = hidden, ignored
	return hidden, ignored
}

func saveLists(hidden, ignored map[string]bool) error {
	keys := func(m map[string]bool) []string {
		var out []string
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	b, _ := json.Marshal(lists{Hidden: keys(hidden), Ignored: keys(ignored)})
	if err := os.MkdirAll(dataDir(), 0o700); err != nil {
		return err
	}
	listsCache.Lock()
	listsCache.hidden = nil // read again
	listsCache.Unlock()
	return fsx.WriteFileAtomic(listsPath(), b, 0o600)
}

// private says whether a conversation is hidden or ignored.
func private(key string) bool {
	h, i := loadLists()
	return h[key] || i[key]
}
