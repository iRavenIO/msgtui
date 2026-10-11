// Package people joins the contacts (contui's cache) with the chats of
// every service: one person, all their handles, one conversation.
package people

import (
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/emersion/go-vcard"
	"gitlab.com/koushamad/tuikit/davcache"
	"gitlab.com/koushamad/tuikit/fsx"

	"gitlab.com/koushamad/msgtui/core"
)

// Person is someone from the contacts, or a handle no contact has.
type Person struct {
	ID     string // "card:<uid>", or "handle:<service:id>"
	Name   string
	Phones []string // E.164
	Emails []string
}

// Thread is a line of the conversation list: a person (with their chats on
// every service) or a group.
type Thread struct {
	Key     string
	Title   string
	Person  *Person // nil for a group
	Chats   []core.Chat
	Last    time.Time
	Unread  int
	Muted   bool
	Channel bool // a broadcast channel
}

// Services are the services the thread's chats are on, newest first.
func (t Thread) Services() []core.Service {
	var out []core.Service
	seen := map[core.Service]bool{}
	for _, c := range t.Chats {
		if !seen[c.Service] {
			seen[c.Service] = true
			out = append(out, c.Service)
		}
	}
	return out
}

// Group says whether the thread is a group chat.
func (t Thread) Group() bool { return t.Person == nil }

// Book is the contacts, indexed by phone and email.
type Book struct {
	People  []*Person
	byPhone map[string]*Person
	byEmail map[string]*Person
	country string
}

// Load reads contui's cache; country is the calling code for numbers
// written without one ("31").
func Load(country string) *Book {
	b := &Book{byPhone: map[string]*Person{}, byEmail: map[string]*Person{}, country: country}
	cache, mod, err := davcache.Snapshot(filepath.Join(filepath.Dir(fsx.DataDir("msgtui")), "contui"))
	if err != nil || mod.IsZero() {
		return b
	}
	for _, col := range cache.Collections {
		for _, o := range col.Objects {
			card, err := vcard.NewDecoder(strings.NewReader(o.Data)).Decode()
			if err != nil {
				continue
			}
			if strings.EqualFold(card.Value("X-ADDRESSBOOKSERVER-KIND"), "group") {
				continue
			}
			p := &Person{ID: "card:" + card.Value(vcard.FieldUID), Name: strings.TrimSpace(card.Value(vcard.FieldFormattedName))}
			for _, v := range card.Values(vcard.FieldTelephone) {
				if n := Normalize(v, country); n != "" {
					p.Phones = append(p.Phones, n)
				}
			}
			for _, v := range card.Values(vcard.FieldEmail) {
				p.Emails = append(p.Emails, strings.ToLower(strings.TrimSpace(v)))
			}
			if p.Name == "" || (len(p.Phones) == 0 && len(p.Emails) == 0) {
				continue
			}
			b.Add(p)
		}
	}
	return b
}

// Add puts a person in the book (a number or address already taken stays
// with its first person).
func (b *Book) Add(p *Person) {
	b.People = append(b.People, p)
	for _, n := range p.Phones {
		if _, ok := b.byPhone[n]; !ok {
			b.byPhone[n] = p
		}
	}
	for _, e := range p.Emails {
		if _, ok := b.byEmail[e]; !ok {
			b.byEmail[e] = p
		}
	}
}

// Find is the person with this handle, if the contacts have them.
func (b *Book) Find(h core.Handle) *Person {
	if h.Phone != "" {
		if p := b.byPhone[Normalize(h.Phone, b.country)]; p != nil {
			return p
		}
	}
	if h.Email != "" {
		if p := b.byEmail[strings.ToLower(h.Email)]; p != nil {
			return p
		}
	}
	return nil
}

// Normalize writes a phone number as E.164 (+31612345678); "" when it is
// not a number. Numbers without a country get country.
func Normalize(s, country string) string {
	s = strings.TrimSpace(s)
	var d strings.Builder
	plus := strings.HasPrefix(s, "+")
	for _, r := range s {
		if unicode.IsDigit(r) {
			d.WriteRune(r)
		}
	}
	n := d.String()
	switch {
	case len(n) < 6:
		return ""
	case plus:
		return "+" + n
	case strings.HasPrefix(n, "00"):
		return "+" + n[2:]
	case strings.HasPrefix(n, "0") && country != "":
		return "+" + country + n[1:]
	case country != "" && len(n) <= 10:
		return "+" + country + n
	}
	return "+" + n
}

// Threads makes the conversation list: chats with the same person merged
// (across services), groups alone, newest first.
func (b *Book) Threads(chats []core.Chat) []Thread {
	byKey := map[string]*Thread{}
	var order []string
	for _, c := range chats {
		var key, title string
		var person *Person
		switch {
		case c.Group:
			key, title = "group:"+c.Key(), c.Name
		default:
			person = b.Find(c.With)
			if person == nil {
				person = &Person{ID: "handle:" + c.With.Key(), Name: firstOf(c.With.Name, c.Name, c.With.Phone, c.ID)}
				if c.With.Phone != "" {
					person.Phones = []string{Normalize(c.With.Phone, b.country)}
				}
				if c.With.Email != "" {
					person.Emails = []string{strings.ToLower(c.With.Email)}
				}
			}
			key, title = person.ID, person.Name
		}
		t := byKey[key]
		if t == nil {
			t = &Thread{Key: key, Title: title, Person: person}
			byKey[key] = t
			order = append(order, key)
		}
		t.Chats = append(t.Chats, c)
		t.Unread += c.Unread
		if c.Last.After(t.Last) {
			t.Last = c.Last
		}
		t.Muted = t.Muted || c.Muted
		t.Channel = t.Channel || c.Channel
	}
	out := make([]Thread, 0, len(order))
	for _, k := range order {
		t := byKey[k]
		if t.Person != nil && t.Last.IsZero() && t.Unread == 0 {
			continue // only a contact on a service, nothing said yet
		}
		sort.SliceStable(t.Chats, func(i, j int) bool { return t.Chats[i].Last.After(t.Chats[j].Last) })
		out = append(out, *t)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Last.After(out[j].Last) })
	return out
}

func firstOf(s ...string) string {
	for _, x := range s {
		if strings.TrimSpace(x) != "" {
			return x
		}
	}
	return ""
}
