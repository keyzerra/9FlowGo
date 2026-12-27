// Package management contains the CRUD use cases behind the /api management API.
package management

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/application/port"
	"github.com/keyzerra/9FlowGo/internal/domain/access"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/combo"
	"github.com/keyzerra/9FlowGo/internal/domain/connection"
	"github.com/keyzerra/9FlowGo/internal/domain/proxypool"
	"github.com/keyzerra/9FlowGo/internal/domain/routing"
	"github.com/keyzerra/9FlowGo/internal/domain/settings"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
	"github.com/keyzerra/9FlowGo/internal/domain/usage"
)

// NewID returns a random UUIDv4 string.
func NewID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{shared.ErrInvalid}, a...)...)
}

// ===================== Connections =====================

type ConnectionService struct {
	Repo     port.ConnectionRepository
	Resolver interface {
		Provider(ctx context.Context, token string) (catalog.Provider, bool, error)
	}
	Clock      port.Clock
	ProxyPools port.ProxyPoolRepository // optional: validates proxyPoolId
}

type CreateConnectionInput struct {
	Status   connection.Status // empty = active
	Provider string
	Name     string
	APIKey   string
	Priority int
	Options  map[string]string
	// AuthType defaults to apikey when empty.
	AuthType connection.AuthType
}

// maxOptionLen bounds one connection option value.
const maxOptionLen = 4096

// cleanOptions keeps only the option keys the provider declares.
func cleanOptions(p catalog.Provider, in map[string]string) (map[string]string, error) {
	if len(in) == 0 {
		return nil, nil
	}
	// The provider-specific data blob is written by credential importers.
	allowed := map[string]bool{proxypool.OptionKey: true, connection.OAuthPSDOptionsKey: true}
	for _, k := range p.Options {
		allowed[k] = true
	}
	out := map[string]string{}
	for k, v := range in {
		if !allowed[k] {
			return nil, invalid("provider %q has no option %q (allowed: %s)", p.ID, k, strings.Join(p.Options, ", "))
		}
		v = strings.TrimSpace(v)
		if len(v) > maxOptionLen {
			return nil, invalid("option %q is too long", k)
		}
		if v != "" {
			out[k] = v
		}
	}
	return out, nil
}

// options cleans connection options and checks a referenced proxy pool exists.
func (s *ConnectionService) options(ctx context.Context, p catalog.Provider, in map[string]string) (map[string]string, error) {
	out, err := cleanOptions(p, in)
	if err != nil {
		return nil, err
	}
	if id := out[proxypool.OptionKey]; id != "" && id != proxypool.None && s.ProxyPools != nil {
		if _, err := s.ProxyPools.Get(ctx, id); err != nil {
			return nil, invalid("Proxy pool not found")
		}
	}
	return out, nil
}

func (s *ConnectionService) Create(ctx context.Context, in CreateConnectionInput) (*connection.Connection, error) {
	p, ok, err := s.Resolver.Provider(ctx, in.Provider)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, invalid("unknown provider %q", in.Provider)
	}
	opts, err := s.options(ctx, p, in.Options)
	if err != nil {
		return nil, err
	}
	authType := in.AuthType
	if authType == "" {
		authType = connection.AuthAPIKey
	}
	key := in.APIKey
	keyless := p.NoAuth || (p.Executor == catalog.ExecutorBedrock && opts["profile"] != "")
	if keyless && strings.TrimSpace(key) == "" {
		key = "none" // the connection only holds settings
	}
	c, err := connection.New(NewID(), p.ID, in.Name, authType, in.Priority, key, s.Clock.Now())
	if err != nil {
		return nil, err
	}
	if keyless {
		c.APIKey = strings.TrimSpace(in.APIKey)
	}
	c.Options = opts
	if in.Status != "" {
		c.Status = in.Status
	}
	return c, s.Repo.Save(ctx, c)
}

func (s *ConnectionService) List(ctx context.Context) ([]*connection.Connection, error) {
	return s.Repo.List(ctx)
}

type UpdateConnectionInput struct {
	Name     *string
	APIKey   *string
	Priority *int
	Active   *bool
	Options  map[string]string // nil = unchanged; replaces all options otherwise
}

func (s *ConnectionService) Update(ctx context.Context, id string, in UpdateConnectionInput) (*connection.Connection, error) {
	c, err := s.Repo.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if in.Name != nil {
		c.Name = *in.Name
	}
	if in.APIKey != nil {
		if strings.TrimSpace(*in.APIKey) == "" {
			return nil, invalid("apiKey cannot be empty")
		}
		c.APIKey = strings.TrimSpace(*in.APIKey)
	}
	if in.Priority != nil {
		if *in.Priority <= 0 {
			return nil, invalid("priority must be >= 1")
		}
		c.Priority = *in.Priority
	}
	if in.Active != nil {
		c.Active = *in.Active
	}
	if in.Options != nil {
		p, ok, err := s.Resolver.Provider(ctx, c.Provider)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, invalid("unknown provider %q", c.Provider)
		}
		if c.Options, err = s.options(ctx, p, in.Options); err != nil {
			return nil, err
		}
	}
	c.UpdatedAt = s.Clock.Now()
	return c, s.Repo.Save(ctx, c)
}

// ResetLocks clears every cooldown on the connection (operator action).
func (s *ConnectionService) ResetLocks(ctx context.Context, id string) (*connection.Connection, error) {
	c, err := s.Repo.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	c.Locks = map[string]time.Time{}
	c.MarkSuccess("", s.Clock.Now())
	return c, s.Repo.Save(ctx, c)
}

func (s *ConnectionService) Delete(ctx context.Context, id string) error {
	return s.Repo.Delete(ctx, id)
}

// ===================== Combos =====================

type ComboService struct {
	Repo    port.ComboRepository
	Planner *routing.ComboPlanner
	Sticky  *routing.StickySessions // optional: smart-combo sessions to reset on change
	Clock   port.Clock
	// Connections and CursorCatalog supply the live Cursor model catalog for
	// the Cursor preset (comboPresets.js buildCursorPresetItems liveModels).
	Connections   port.ConnectionRepository
	CursorCatalog *CursorCatalog
	// NameTaken reports names in use elsewhere (optional).
	NameTaken func(ctx context.Context, name string) (bool, error)
}

type ComboInput struct {
	Name     string
	Models   []string
	Strategy routing.ComboStrategy
	Config   combo.Config
	// Kind is the combo kind; nil keeps the current one on update.
	Kind *string
}

func (s *ComboService) reset(name string) {
	s.Planner.Reset(name)
	if s.Sticky != nil {
		s.Sticky.Clear(name)
	}
}

// ResetRotation restarts round-robin and forgets smart sessions of all combos.
func (s *ComboService) ResetRotation() { s.reset("") }

// free refuses a name a model with instructions already has.
func (s *ComboService) free(ctx context.Context, name string) error {
	if s.NameTaken == nil {
		return nil
	}
	if taken, err := s.NameTaken(ctx, name); err != nil || !taken {
		return err
	}
	return fmt.Errorf("%w: %q is already the name of a prompt injection", shared.ErrConflict, name)
}

func (s *ComboService) Create(ctx context.Context, in ComboInput) (*combo.Combo, error) {
	if err := s.free(ctx, in.Name); err != nil {
		return nil, err
	}
	if _, err := s.Repo.GetByName(ctx, in.Name); err == nil {
		return nil, fmt.Errorf("%w: combo %q already exists", shared.ErrConflict, in.Name)
	} else if !errors.Is(err, shared.ErrNotFound) {
		return nil, err
	}
	kind := ""
	if in.Kind != nil {
		kind = *in.Kind
	}
	c, err := combo.NewWithKind(NewID(), in.Name, kind, in.Models, in.Strategy, s.Clock.Now())
	if err != nil {
		return nil, err
	}
	if err := c.Configure(in.Strategy, in.Config, s.Clock.Now()); err != nil {
		return nil, err
	}
	return c, s.Repo.Save(ctx, c)
}

func (s *ComboService) List(ctx context.Context) ([]*combo.Combo, error) { return s.Repo.List(ctx) }

func (s *ComboService) Update(ctx context.Context, id string, in ComboInput) (*combo.Combo, error) {
	c, err := s.Repo.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if in.Name != c.Name {
		if err := s.free(ctx, in.Name); err != nil {
			return nil, err
		}
		if other, err := s.Repo.GetByName(ctx, in.Name); err == nil && other.ID != id {
			return nil, fmt.Errorf("%w: combo %q already exists", shared.ErrConflict, in.Name)
		}
	}
	old := c.Name
	if in.Kind != nil {
		k := strings.TrimSpace(*in.Kind)
		if !combo.Kinds[k] {
			return nil, fmt.Errorf("%w: unknown combo kind %q", shared.ErrInvalid, k)
		}
		if k == "llm" {
			k = ""
		}
		c.Kind = k
	}
	if err := c.Update(in.Name, in.Models, in.Strategy, s.Clock.Now()); err != nil {
		return nil, err
	}
	if err := c.Configure(in.Strategy, in.Config, s.Clock.Now()); err != nil {
		return nil, err
	}
	s.reset(old)
	s.reset(c.Name)
	return c, s.Repo.Save(ctx, c)
}

func (s *ComboService) Delete(ctx context.Context, id string) error {
	if c, err := s.Repo.Get(ctx, id); err == nil {
		s.reset(c.Name)
	}
	return s.Repo.Delete(ctx, id)
}

// ===================== Aliases =====================

type AliasService struct {
	Repo port.AliasRepository
}

func (s *AliasService) List(ctx context.Context) (map[string]string, error) { return s.Repo.List(ctx) }

func (s *AliasService) Set(ctx context.Context, alias, target string) error {
	alias, target = strings.TrimSpace(alias), strings.TrimSpace(target)
	if alias == "" || strings.Contains(alias, "/") {
		return invalid("alias must be non-empty and contain no '/'")
	}
	if _, bare := catalog.ParseModelString(target); bare {
		return invalid("target must be provider/model")
	}
	return s.Repo.Set(ctx, alias, target)
}

func (s *AliasService) Delete(ctx context.Context, alias string) error {
	return s.Repo.Delete(ctx, alias)
}

// ===================== Provider nodes =====================

type NodeService struct {
	Repo    port.NodeRepository
	Catalog port.ProviderCatalog
	// Connections, when set, follow their node: a prefix change moves them to
	// the new provider id and DeleteWithConnections removes them (9router
	// api/provider-nodes/[id]).
	Connections port.ConnectionRepository
	// Prefs and Settings, when set, follow their node the same way.
	Prefs    port.ModelPrefsRepository
	Settings port.SettingsRepository
	Images   port.ProviderImageRepository // optional
}

type NodeInput struct {
	Prefix  string
	Name    string
	Format  shared.Format
	BaseURL string
	// IDPrefix marks the node type in its id (custom embedding nodes).
	IDPrefix string
}

func (s *NodeService) Create(ctx context.Context, in NodeInput) (catalog.ProviderNode, error) {
	if in.IDPrefix == "" {
		in.IDPrefix = catalog.NodeIDPrefix(in.Format)
	}
	return s.save(ctx, in.IDPrefix+NewID(), in)
}

func (s *NodeService) Update(ctx context.Context, id string, in NodeInput) (catalog.ProviderNode, error) {
	old, err := s.Repo.Get(ctx, id)
	if err != nil {
		return catalog.ProviderNode{}, err
	}
	n, err := s.save(ctx, id, in)
	if err != nil || old.Prefix == n.Prefix {
		return n, err
	}
	if err := s.moveModels(ctx, old.Prefix, n.Prefix); err != nil {
		return n, err
	}
	if s.Connections == nil {
		return n, nil
	}
	// Connections name a node's provider by its prefix.
	cs, err := s.Connections.ListByProvider(ctx, old.Prefix)
	if err != nil {
		return n, err
	}
	for _, c := range cs {
		c.Provider = n.Prefix
		if err := s.Connections.Save(ctx, c); err != nil {
			return n, err
		}
	}
	return n, nil
}

// moveModels gives the models and settings stored under prefix from to the
// prefix to; an empty to removes them.
func (s *NodeService) moveModels(ctx context.Context, from, to string) error {
	if s.Prefs != nil {
		custom, err := s.Prefs.CustomModels(ctx)
		if err != nil {
			return err
		}
		for _, m := range custom {
			if m.Provider != from {
				continue
			}
			if to != "" {
				moved := m
				moved.Provider = to
				if _, err := s.Prefs.AddCustom(ctx, moved); err != nil {
					return err
				}
			}
			if err := s.Prefs.DeleteCustom(ctx, from, m.ID, m.Type); err != nil {
				return err
			}
		}
		disabled, err := s.Prefs.Disabled(ctx)
		if err != nil {
			return err
		}
		if ids := disabled[from]; len(ids) > 0 {
			if to != "" {
				if err := s.Prefs.Disable(ctx, to, ids); err != nil {
					return err
				}
			}
			if err := s.Prefs.Enable(ctx, from, nil); err != nil {
				return err
			}
		}
	}
	if s.Settings == nil {
		return nil
	}
	st, err := s.Settings.Get(ctx)
	if err != nil {
		return err
	}
	a := moveKey(&st.ProviderStrategies, from, to)
	b := moveKey(&st.ProviderOverrides, from, to)
	c := moveKey(&st.ProviderThinking, from, to)
	if !a && !b && !c {
		return nil
	}
	return s.Settings.Save(ctx, st)
}

// moveKey renames a key in a copy of *m; an empty to drops it.
func moveKey[V any](m *map[string]V, from, to string) bool {
	v, ok := (*m)[from]
	if !ok {
		return false
	}
	next := maps.Clone(*m)
	delete(next, from)
	if to != "" {
		next[to] = v
	}
	*m = next
	return true
}

// DeleteWithConnections removes the node, its connections and its models.
func (s *NodeService) DeleteWithConnections(ctx context.Context, id string) error {
	n, err := s.Repo.Get(ctx, id)
	if err != nil {
		return err
	}
	if s.Connections != nil {
		cs, err := s.Connections.ListByProvider(ctx, n.Prefix)
		if err != nil {
			return err
		}
		for _, c := range cs {
			if err := s.Connections.Delete(ctx, c.ID); err != nil {
				return err
			}
		}
	}
	if err := s.moveModels(ctx, n.Prefix, ""); err != nil {
		return err
	}
	if s.Images != nil {
		if err := s.Images.SetImage(ctx, id, nil); err != nil {
			return err
		}
	}
	return s.Repo.Delete(ctx, id)
}

func (s *NodeService) save(ctx context.Context, id string, in NodeInput) (catalog.ProviderNode, error) {
	n, err := catalog.NewProviderNode(id, in.Prefix, in.Name, in.Format, in.BaseURL)
	if err != nil {
		return n, err
	}
	if _, clash := s.Catalog.Lookup(n.Prefix); clash {
		return n, fmt.Errorf("%w: prefix %q is a built-in provider", shared.ErrConflict, n.Prefix)
	}
	nodes, err := s.Repo.List(ctx)
	if err != nil {
		return n, err
	}
	for _, o := range nodes {
		if o.Prefix == n.Prefix && o.ID != id {
			return n, fmt.Errorf("%w: prefix %q already used", shared.ErrConflict, n.Prefix)
		}
	}
	if err := s.Repo.Save(ctx, n); err != nil {
		return n, err
	}
	return s.Repo.Get(ctx, id) // with its timestamps
}

func (s *NodeService) List(ctx context.Context) ([]catalog.ProviderNode, error) {
	return s.Repo.List(ctx)
}
func (s *NodeService) Delete(ctx context.Context, id string) error { return s.Repo.Delete(ctx, id) }

// ===================== API keys =====================

type KeyService struct {
	Repo      port.APIKeyRepository
	Format    access.KeyFormat
	MachineID string
	Clock     port.Clock
}

type KeyInput struct {
	Name       string
	Restricted bool
	Allow      []string
	ExpiresAt  *time.Time
	Note       string
	Limit      *access.Limit
	Dashboard  bool
}

func (s *KeyService) Create(ctx context.Context, in KeyInput) (*access.APIKey, error) {
	key, _, err := s.Format.Generate(s.MachineID)
	if err != nil {
		return nil, err
	}
	k := &access.APIKey{
		ID: NewID(), Key: key, Name: strings.TrimSpace(in.Name), MachineID: s.MachineID, Active: true,
		Restricted: in.Restricted, Allow: in.Allow, ExpiresAt: in.ExpiresAt, CreatedAt: s.Clock.Now(),
		Note: in.Note, Limit: in.Limit, Dashboard: in.Dashboard,
	}
	return k, s.Repo.Save(ctx, k)
}

func (s *KeyService) List(ctx context.Context) ([]*access.APIKey, error) { return s.Repo.List(ctx) }

type KeyUpdate struct {
	Name       *string
	Active     *bool
	Restricted *bool
	Allow      *[]string
	// SetExpiry applies ExpiresAt (nil clears the expiry).
	SetExpiry bool
	ExpiresAt *time.Time
	Note      *string
	// SetLimit applies Limit (nil clears it).
	SetLimit  bool
	Limit     *access.Limit
	Dashboard *bool
}

func (s *KeyService) Update(ctx context.Context, id string, in KeyUpdate) (*access.APIKey, error) {
	k, err := s.Repo.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if in.Name != nil {
		k.Name = *in.Name
	}
	if in.Active != nil {
		k.Active = *in.Active
	}
	if in.Restricted != nil {
		k.Restricted = *in.Restricted
	}
	if in.Allow != nil {
		k.Allow = *in.Allow
	}
	if in.SetExpiry {
		k.ExpiresAt = in.ExpiresAt
	}
	if in.Note != nil {
		k.Note = *in.Note
	}
	if in.SetLimit {
		k.Limit = in.Limit
	}
	if in.Dashboard != nil {
		k.Dashboard = *in.Dashboard
	}
	return k, s.Repo.Save(ctx, k)
}

func (s *KeyService) Delete(ctx context.Context, id string) error { return s.Repo.Delete(ctx, id) }

// ===================== Proxy pools =====================

type ProxyPoolService struct {
	Repo        port.ProxyPoolRepository
	Connections port.ConnectionRepository
	Settings    port.SettingsRepository
	Tester      port.ProxyTester
	Clock       port.Clock
	Deployer    port.RelayDeployer // optional
}

func (s *ProxyPoolService) List(ctx context.Context) ([]*proxypool.Pool, error) {
	return s.Repo.List(ctx)
}
func (s *ProxyPoolService) Get(ctx context.Context, id string) (*proxypool.Pool, error) {
	return s.Repo.Get(ctx, id)
}

func (s *ProxyPoolService) Create(ctx context.Context, in proxypool.Input) (*proxypool.Pool, error) {
	p, err := proxypool.New(NewID(), in, s.Clock.Now())
	if err != nil {
		return nil, err
	}
	return p, s.Repo.Save(ctx, p)
}

func (s *ProxyPoolService) Update(ctx context.Context, id string, in proxypool.Input) (*proxypool.Pool, error) {
	p, err := s.Repo.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := p.Update(in, s.Clock.Now()); err != nil {
		return nil, err
	}
	return p, s.Repo.Save(ctx, p)
}

// Bound counts the connections that use each pool.
func (s *ProxyPoolService) Bound(ctx context.Context) (map[string]int, error) {
	conns, err := s.Connections.List(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, c := range conns {
		if id := c.Option(proxypool.OptionKey, ""); id != "" {
			out[id]++
		}
	}
	return out, nil
}

func (s *ProxyPoolService) Delete(ctx context.Context, id string) error {
	return s.Repo.Delete(ctx, id)
}

// Test checks the pool's proxy and records the outcome.
func (s *ProxyPoolService) Test(ctx context.Context, id, testURL string, timeout time.Duration) (port.ProxyTestResult, error) {
	p, err := s.Repo.Get(ctx, id)
	if err != nil {
		return port.ProxyTestResult{}, err
	}
	var res port.ProxyTestResult
	if p.IsRelay() {
		res = s.Tester.TestRelay(ctx, p.ProxyURL, p.RelaySecret, testURL, timeout)
	} else {
		res = s.Tester.Test(ctx, p.ProxyURL, testURL, timeout)
	}
	msg := res.Error
	if msg == "" && !res.OK {
		msg = fmt.Sprintf("Proxy test failed with status %d", res.Status)
	}
	p.RecordTest(res.OK, msg, s.Clock.Now())
	p.Active = res.OK
	return res, s.Repo.Save(ctx, p)
}

// RelayPlatforms lists the serverless platforms the relay can be deployed to.
var RelayPlatforms = []string{proxypool.TypeVercel, proxypool.TypeCloudflare, proxypool.TypeDeno, proxypool.TypeNetlify}

var notSiteName = regexp.MustCompile(`[^a-z0-9]+`)

// NewRelaySecret returns a random relay secret (hex, 64 chars).
func NewRelaySecret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// DeployRelay deploys the relay worker to a serverless platform with a fresh
// secret and creates the matching pool. The platform credentials are used
// for this call only and never stored.
func (s *ProxyPoolService) DeployRelay(ctx context.Context, platform, name string, creds map[string]string) (*proxypool.Pool, error) {
	if s.Deployer == nil {
		return nil, fmt.Errorf("%w: relay deployment is not available", shared.ErrInvalid)
	}
	if !slices.Contains(RelayPlatforms, platform) {
		return nil, fmt.Errorf("%w: unknown relay platform %q", shared.ErrInvalid, platform)
	}
	name = strings.TrimSpace(name)
	if platform == proxypool.TypeNetlify { // it becomes a subdomain
		name = strings.Trim(notSiteName.ReplaceAllString(strings.ToLower(name), "-"), "-")
	}
	if name == "" {
		name = "relay-" + strconv.FormatInt(s.Clock.Now().UnixMilli(), 36)
	}
	secret := NewRelaySecret()
	endpoint, err := s.Deployer.Deploy(ctx, port.RelayDeployRequest{Platform: platform, Name: name, Secret: secret, Credentials: creds})
	if err != nil {
		return nil, err
	}
	return s.Create(ctx, proxypool.Input{Name: name, Type: platform, ProxyURL: endpoint, RelaySecret: secret, Active: true})
}

// RelayTemplate returns worker source with a fresh secret for a manual
// deploy; the caller creates the pool with the same secret.
func (s *ProxyPoolService) RelayTemplate(platform string) (code, secret string, err error) {
	if s.Deployer == nil {
		return "", "", fmt.Errorf("%w: relay templates are not available", shared.ErrInvalid)
	}
	secret = NewRelaySecret()
	code, err = s.Deployer.Template(platform, secret)
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", shared.ErrInvalid, err)
	}
	return code, secret, nil
}

// ===================== Settings =====================

type SettingsService struct {
	Repo    port.SettingsRepository
	Planner *routing.ComboPlanner
}

func (s *SettingsService) Get(ctx context.Context) (settings.Settings, error) { return s.Repo.Get(ctx) }

func (s *SettingsService) Replace(ctx context.Context, st settings.Settings) (settings.Settings, error) {
	if err := st.Validate(); err != nil {
		return st, err
	}
	if err := s.Repo.Save(ctx, st); err != nil {
		return st, err
	}
	s.Planner.Reset("")
	return st, nil
}

// ===================== Usage & pricing =====================

type UsageService struct {
	Repo    port.UsageRepository
	Pricing port.PricingRepository
	Names   UsageNames // optional display-name sources for detail views
	Clock   port.Clock // optional; time.Now when nil
}

// Summary aggregates usage per provider/model.
type Summary struct {
	Key        string  `json:"key"`
	Requests   int     `json:"requests"`
	Prompt     int64   `json:"promptTokens"`
	Completion int64   `json:"completionTokens"`
	Cost       float64 `json:"cost"`
}

func (s *UsageService) History(ctx context.Context, f port.UsageFilter) ([]usage.Record, error) {
	if f.Limit <= 0 || f.Limit > 1000 {
		f.Limit = 200
	}
	return s.Repo.List(ctx, f)
}

func (s *UsageService) Stats(ctx context.Context, since time.Time) ([]Summary, error) {
	recs, err := s.Repo.List(ctx, port.UsageFilter{Since: since, Limit: 100000})
	if err != nil {
		return nil, err
	}
	agg := map[string]*Summary{}
	for _, r := range recs {
		k := r.Provider + "/" + r.Model
		sm := agg[k]
		if sm == nil {
			sm = &Summary{Key: k}
			agg[k] = sm
		}
		sm.Requests++
		sm.Prompt += r.Tokens.Prompt
		sm.Completion += r.Tokens.Completion
		sm.Cost += r.Cost
	}
	out := make([]Summary, 0, len(agg))
	for _, v := range agg {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Requests > out[j].Requests })
	return out, nil
}

func (s *UsageService) SetPricing(ctx context.Context, provider, model string, p usage.Pricing) error {
	if provider == "" || model == "" {
		return invalid("provider and model are required")
	}
	if p.Input < 0 || p.Output < 0 || p.CacheRead < 0 || p.CacheWrite < 0 {
		return invalid("prices must be >= 0")
	}
	return s.Pricing.Set(ctx, provider, model, p)
}

// ResetPricing removes operator prices ("" = any provider / model).
func (s *UsageService) ResetPricing(ctx context.Context, provider, model string) error {
	return s.Pricing.Delete(ctx, provider, model)
}

func (s *UsageService) ListPricing(ctx context.Context) (map[string]usage.Pricing, error) {
	return s.Pricing.List(ctx)
}
