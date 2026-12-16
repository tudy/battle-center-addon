// Package ha is the hub's link to Home Assistant: the ha.service action and the entity list for the builder's picker.
// It talks to the Supervisor's core API inside the add-on, or to a fake on 127.0.0.1 in tests.
package ha

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/tudy/tuditek-hub/core/actions"
)

// allowed is the exact list of "domain.service" pairs a phone key may call (contract/routines/README.md).
// Locks, alarm panels, heating and scripts are never here.
var allowed = map[string]bool{
	"light.turn_on": true, "light.turn_off": true, "light.toggle": true,
	"scene.turn_on":  true,
	"switch.turn_on": true, "switch.turn_off": true, "switch.toggle": true,
	"fan.turn_on": true, "fan.turn_off": true, "fan.toggle": true,
	"media_player.media_play_pause": true, "media_player.media_play": true, "media_player.media_pause": true,
	"media_player.turn_on": true, "media_player.turn_off": true, "media_player.media_stop": true,
	"media_player.volume_set": true, "media_player.volume_mute": true,
	"vacuum.start": true, "vacuum.return_to_base": true,
	"cover.open_cover": true, "cover.close_cover": true, "cover.stop_cover": true,
	"input_boolean.turn_on": true, "input_boolean.turn_off": true, "input_boolean.toggle": true,
	"button.press": true,
}

// deskOnly is what a phone key never runs, whatever the service: all heating and scripts (heating and
// anything that runs while away need the owner at the desk), plus the Dyson fan heater (deskEntity).
var deskOnly = map[string]bool{"climate": true, "script": true}
var deskEntity = map[string]bool{"fan.master_bedroom": true}

// targetKeys are data keys that would widen a call to other entities, so the door refuses them.
var targetKeys = []string{"entity_id", "area_id", "device_id", "floor_id", "label_id"}

// listedDomain says whether the picker shows a domain: a phone key may call one of its services.
func listedDomain(domain string) bool {
	for pair := range allowed {
		if strings.HasPrefix(pair, domain+".") {
			return true
		}
	}
	return false
}

const catalogTTL = 60 * time.Second

// Entity is one Home Assistant entity of an allowed domain, as the catalog lists it.
type Entity struct {
	EntityID string `json:"entityId"`
	Name     string `json:"name"`
	Domain   string `json:"domain"`
	Area     string `json:"area"` // shortcut: /api/states has no area and is always empty, upgrade when the picker groups by area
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
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	out, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("home assistant answered %d", res.StatusCode)
	}
	return out, nil
}

// CallService runs domain.service on entityIDs with extra data (a JSON object, may be empty).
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
	return err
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
	out := []Entity{}
	for _, s := range states {
		domain, _, ok := strings.Cut(s.EntityID, ".")
		if !ok || !listedDomain(domain) || deskEntity[s.EntityID] {
			continue
		}
		name := s.Attributes.Name
		if name == "" {
			name = s.EntityID
		}
		out = append(out, Entity{EntityID: s.EntityID, Name: name, Domain: domain})
	}
	c.cache, c.cacheAt = out, c.now()
	return out, nil
}

// Register adds the ha.service kind (hub, safe) and the entity list to the catalog.
func Register(reg *actions.Registry, c *Client) {
	reg.Register("ha.service", "hub", true, func(raw json.RawMessage) error {
		var a struct {
			Domain   string          `json:"domain"`
			Service  string          `json:"service"`
			EntityID []string        `json:"entityId"`
			Data     json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(raw, &a); err != nil {
			return err
		}
		if deskOnly[a.Domain] {
			return fmt.Errorf("%s is desk only: not run from a phone", a.Domain)
		}
		if !allowed[a.Domain+"."+a.Service] {
			return fmt.Errorf("service %s.%s is not allowed", a.Domain, a.Service)
		}
		for _, id := range a.EntityID {
			if !strings.HasPrefix(id, a.Domain+".") {
				return fmt.Errorf("entity %q is not in domain %q", id, a.Domain)
			}
			if deskEntity[id] {
				return fmt.Errorf("%s is desk only: not run from a phone", id)
			}
		}
		if len(a.Data) > 0 {
			var d map[string]json.RawMessage
			if err := json.Unmarshal(a.Data, &d); err != nil {
				return err
			}
			for _, k := range targetKeys {
				if _, ok := d[k]; ok {
					return fmt.Errorf("data.%s is not allowed: name the entities in entityId", k)
				}
			}
		}
		return c.CallService(a.Domain, a.Service, a.EntityID, a.Data)
	})
	reg.SetEntities(func() (any, error) { return c.Entities() })
}
