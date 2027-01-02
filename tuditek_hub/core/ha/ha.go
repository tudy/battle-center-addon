// Package ha is the hub's link to Home Assistant: the ha.service action and the entity list for the builder's picker.
// It talks to the Supervisor's core API inside the add-on, or to a fake on 127.0.0.1 in tests.
package ha

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
)

// allowed is the contract's list (contract/routines/README.md). Locks and alarm panels are never here.
var allowed = map[string]bool{
	"light": true, "scene": true, "switch": true, "fan": true, "media_player": true, "vacuum": true,
	"cover": true, "input_boolean": true, "script": true, "button": true, "climate": true,
}

const catalogTTL = 60 * time.Second

// Entity is one Home Assistant entity of an allowed domain, as the catalog lists it.
type Entity struct {
	EntityID string `json:"entityId"`
	Name     string `json:"name"`
	Domain   string `json:"domain"`
	Area     string `json:"area"` // the room's name, "" when it has none
}

// Client calls Home Assistant's REST API with a bearer token.
type Client struct {
	base, token string
	hc          *http.Client
	now         func() time.Time

	mu      sync.Mutex
	cache   []Entity
	cacheAt time.Time
}

// New makes a client for base (for example http://supervisor/core/api) with its bearer token.
func New(base, token string) *Client {
	return &Client{base: strings.TrimRight(base, "/"), token: token, hc: &http.Client{Timeout: 10 * time.Second}, now: time.Now}
}

func (c *Client) do(method, path string, body any) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.hc.Do(req)
	if dial := (*net.OpError)(nil); errors.As(err, &dial) && dial.Op == "dial" {
		return nil, err // it never left the hub
	} else if err != nil {
		return nil, fmt.Errorf("%w: %w", actions.ErrNoAnswer, err)
	}
	defer res.Body.Close()
	out, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", actions.ErrNoAnswer, err)
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("home assistant answered %d", res.StatusCode)
	}
	return out, nil
}

// onOff are the domains whose state is simply on or off.
var onOff = map[string]bool{"light": true, "switch": true, "fan": true, "input_boolean": true}

// state reads what an entity is now.
func (c *Client) state(id string) (string, error) {
	raw, err := c.do("GET", "/states/"+url.PathEscape(id), nil)
	if err != nil {
		return "", err
	}
	var s struct{ State string }
	err = json.Unmarshal(raw, &s)
	return s.State, err
}

// toggle sends on or off, whichever each entity is not. A toggle that arrives twice would undo itself.
func (c *Client) toggle(domain string, ids []string, data json.RawMessage) error {
	if len(ids) == 0 {
		return fmt.Errorf("toggle needs entityId")
	}
	var on, off []string // to turn on, to turn off
	for _, id := range ids {
		s, err := c.state(id)
		if err != nil {
			return fmt.Errorf("%s does not say if it is on: %v", id, err) // nothing was sent, so this is not ErrNoAnswer
		}
		if s == "on" {
			off = append(off, id)
		} else {
			on = append(on, id)
		}
	}
	if len(on) > 0 {
		if err := c.CallService(domain, "turn_on", on, data); err != nil || len(off) == 0 {
			return err
		}
	}
	err := c.CallService(domain, "turn_off", off, offData(data))
	if err != nil && len(on) > 0 {
		return fmt.Errorf("%w for all of them: %v", actions.ErrNoAnswer, err) // half is done: the same key must not run again
	}
	return err
}

// offData keeps what turn_off also takes; it refuses a brightness or a color.
func offData(data json.RawMessage) json.RawMessage {
	var all, out map[string]json.RawMessage
	json.Unmarshal(data, &all)
	if t, ok := all["transition"]; ok {
		out = map[string]json.RawMessage{"transition": t}
	}
	b, _ := json.Marshal(out)
	return b
}

// is reports whether every entity reads want. Without an answer it does not.
func (c *Client) is(want string, ids []string) bool {
	for _, id := range ids {
		if s, err := c.state(id); err != nil || s != want {
			return false
		}
	}
	return len(ids) > 0
}

// CallService runs domain.service on entityIDs with extra data (a JSON object, may be empty). When Home Assistant took the
// call and did not answer in time, an on or off is checked against the real state; what stays open is actions.ErrNoAnswer.
func (c *Client) CallService(domain, service string, entityIDs []string, data json.RawMessage) error {
	body := map[string]any{}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &body); err != nil {
			return fmt.Errorf("data must be an object: %w", err)
		}
		if body == nil { // data was JSON null
			body = map[string]any{}
		}
	}
	if len(entityIDs) > 0 {
		body["entity_id"] = entityIDs
	}
	_, err := c.do("POST", "/services/"+url.PathEscape(domain)+"/"+url.PathEscape(service), body)
	if !errors.Is(err, actions.ErrNoAnswer) {
		return err
	}
	if want := map[string]string{"turn_on": "on", "turn_off": "off"}[service]; want != "" && onOff[domain] && c.is(want, entityIDs) {
		return nil
	}
	return err
}

// roomsTemplate asks Home Assistant's area registry, which the REST API shows only to a template: [[room, [entity ids]]].
const roomsTemplate = `{% set ns = namespace(r=[]) %}{% for a in areas() %}{% set ns.r = ns.r + [[area_name(a), area_entities(a)]] %}{% endfor %}{{ ns.r | to_json }}`

// rooms gives each entity's room by entity id. Without an answer the list is shown with no rooms.
func (c *Client) rooms() map[string]string {
	out := map[string]string{}
	var areas [][2]json.RawMessage
	raw, err := c.do("POST", "/template", map[string]string{"template": roomsTemplate})
	if err == nil {
		err = json.Unmarshal(raw, &areas)
	}
	if err != nil {
		log.Printf("ha: rooms: %v", err)
		return out
	}
	for _, a := range areas {
		var name string
		var ids []string
		if json.Unmarshal(a[0], &name) != nil || json.Unmarshal(a[1], &ids) != nil {
			continue
		}
		for _, id := range ids {
			out[id] = name
		}
	}
	return out
}

// Entities lists the entities of the allowed domains. The answer is cached for 60 seconds.
func (c *Client) Entities() ([]Entity, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cache != nil && c.now().Sub(c.cacheAt) < catalogTTL {
		return c.cache, nil
	}
	raw, err := c.do("GET", "/states", nil)
	if err != nil {
		return nil, err
	}
	var states []struct {
		EntityID   string `json:"entity_id"`
		Attributes struct {
			Name string `json:"friendly_name"`
		} `json:"attributes"`
	}
	if err := json.Unmarshal(raw, &states); err != nil {
		return nil, err
	}
	rooms := c.rooms()
	out := []Entity{}
	for _, s := range states {
		domain, _, ok := strings.Cut(s.EntityID, ".")
		if !ok || !allowed[domain] {
			continue
		}
		name := s.Attributes.Name
		if name == "" {
			name = s.EntityID
		}
		out = append(out, Entity{EntityID: s.EntityID, Name: name, Domain: domain, Area: rooms[s.EntityID]})
	}
	c.cache, c.cacheAt = out, c.now()
	return out, nil
}

// Register adds the ha.service kind (hub, safe) and the entity list to the catalog.
func Register(reg *actions.Registry, c *Client) {
	reg.RegisterHouse("ha.service", func(raw json.RawMessage) error {
		var a struct {
			Domain   string          `json:"domain"`
			Service  string          `json:"service"`
			EntityID []string        `json:"entityId"`
			Data     json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(raw, &a); err != nil {
			return err
		}
		if !allowed[a.Domain] {
			return fmt.Errorf("domain %q is not allowed", a.Domain)
		}
		if a.Service == "" {
			return fmt.Errorf("service is required")
		}
		for _, id := range a.EntityID {
			if !strings.HasPrefix(id, a.Domain+".") {
				return fmt.Errorf("entity %q is not in domain %q", id, a.Domain)
			}
		}
		if a.Service == "toggle" && onOff[a.Domain] {
			return c.toggle(a.Domain, a.EntityID, a.Data)
		}
		return c.CallService(a.Domain, a.Service, a.EntityID, a.Data)
	})
	reg.SetEntities(func() (any, error) { return c.Entities() })
}
