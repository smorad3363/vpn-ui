package router

import (
	"context"
	"maps"
	"slices"
	"sync"

	"github.com/xtls/xray-core/common"
	"github.com/xtls/xray-core/common/errors"
	"github.com/xtls/xray-core/common/serial"
	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/features/dns"
	"github.com/xtls/xray-core/features/outbound"
	"github.com/xtls/xray-core/features/routing"
	routing_dns "github.com/xtls/xray-core/features/routing/dns"
	"google.golang.org/protobuf/proto"
)

// Router is an implementation of routing.Router.
type Router struct {
	domainStrategy Config_DomainStrategy
	rules          []*Rule
	balancers      map[string]*Balancer
	balancerRules  map[string]*BalancingRule
	dns            dns.Client

	ctx        context.Context
	ohm        outbound.Manager
	dispatcher routing.Dispatcher
	mu         sync.Mutex
}

// Route is an implementation of routing.Route.
type Route struct {
	routing.Context
	outboundGroupTags []string
	outboundTag       string
	ruleTag           string
}

// Init initializes the Router.
func (r *Router) Init(ctx context.Context, config *Config, d dns.Client, ohm outbound.Manager, dispatcher routing.Dispatcher) error {
	r.dns = d
	r.ctx = ctx
	r.ohm = ohm
	r.dispatcher = dispatcher
	return r.ReloadRules(config, false)
}

// PickRoute implements routing.Router.
func (r *Router) PickRoute(ctx routing.Context) (routing.Route, error) {
	originalCtx := ctx
	rule, ctx, err := r.pickRouteInternal(ctx)
	if err != nil {
		return nil, err
	}
	tag, err := rule.GetTag()
	if err != nil {
		return nil, err
	}
	if rule.Webhook != nil {
		rule.Webhook.Fire(originalCtx, tag)
	}
	return &Route{Context: ctx, outboundTag: tag, ruleTag: rule.RuleTag}, nil
}

// AddRule implements routing.Router.
func (r *Router) AddRule(config *serial.TypedMessage, shouldAppend bool) error {

	inst, err := config.GetInstance()
	if err != nil {
		return err
	}
	if c, ok := inst.(*Config); ok {
		return r.ReloadRules(c, shouldAppend)
	}
	return errors.New("AddRule: config type error")
}

func (r *Router) ReloadRules(config *Config, shouldAppend bool) error {
	r.mu.Lock()
	retired, err := r.reloadRules(config, shouldAppend)
	r.mu.Unlock()
	closeRuleWebhooks(retired)
	return err
}

// Construct the next table before publishing it. A bad rule, including one
// late in the list, must leave the previous table and API route intact.
func (r *Router) reloadRules(config *Config, shouldAppend bool) ([]*Rule, error) {
	balancers := make(map[string]*Balancer, len(config.BalancingRule))
	balancerRules := make(map[string]*BalancingRule, len(config.BalancingRule))
	var rules []*Rule
	if shouldAppend {
		maps.Copy(balancers, r.balancers)
		maps.Copy(balancerRules, r.balancerRules)
		rules = slices.Clone(r.rules)
	}
	for _, spec := range config.BalancingRule {
		if _, duplicate := balancers[spec.Tag]; duplicate {
			return nil, errors.New("duplicate balancer tag ", spec.Tag)
		}
		balancer := r.balancers[spec.Tag]
		if balancer == nil || !proto.Equal(r.balancerRules[spec.Tag], spec) {
			var err error
			balancer, err = spec.Build(r.ohm, r.dispatcher)
			if err != nil {
				return nil, err
			}
			balancer.InjectContext(r.ctx)
		}
		balancers[spec.Tag] = balancer
		balancerRules[spec.Tag] = spec
	}

	// A replacement has the same rule-tag semantics as a startup config. In
	// particular, the panel can derive a source-IP match and a native user
	// match with the same tag from one operator rule.
	tags := make(map[string]bool)
	for _, rule := range rules {
		tags[rule.RuleTag] = true
	}
	start := len(rules)
	for _, spec := range config.Rule {
		tag := spec.GetRuleTag()
		if shouldAppend && tag != "" && tags[tag] {
			return rules[start:], errors.New("duplicate ruleTag ", tag)
		}
		condition, err := spec.BuildCondition()
		if err != nil {
			return rules[start:], err
		}
		balancingTag := spec.GetBalancingTag()
		balancer := balancers[balancingTag]
		if balancingTag != "" && balancer == nil {
			return rules[start:], errors.New("balancer ", balancingTag, " not found")
		}
		webhook, err := NewWebhookNotifier(spec.GetWebhook())
		if err != nil {
			return rules[start:], err
		}
		rules = append(rules, &Rule{
			Condition: condition,
			Tag:       spec.GetTag(),
			RuleTag:   tag,
			Balancer:  balancer,
			Webhook:   webhook,
		})
		tags[tag] = true
	}

	var retired []*Rule
	if !shouldAppend {
		retired = r.rules
		r.domainStrategy = config.DomainStrategy
	}
	r.rules, r.balancers, r.balancerRules = rules, balancers, balancerRules
	return retired, nil
}

func (r *Router) RuleExists(tag string) bool {
	if tag == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rule := range r.rules {
		if rule.RuleTag == tag {
			return true
		}
	}
	return false
}

// RemoveRule implements routing.Router.
func (r *Router) RemoveRule(tag string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	newRules := []*Rule{}
	if tag != "" {
		for _, rule := range r.rules {
			if rule.RuleTag != tag {
				newRules = append(newRules, rule)
			} else if rule.Webhook != nil {
				rule.Webhook.Close()
			}
		}
		r.rules = newRules
		return nil
	}
	return errors.New("empty tag name!")

}

// ListRule implements routing.Router
func (r *Router) ListRule() []routing.Route {
	r.mu.Lock()
	defer r.mu.Unlock()
	ruleList := make([]routing.Route, 0)
	for _, rule := range r.rules {
		ruleList = append(ruleList, &Route{
			outboundTag: rule.Tag,
			ruleTag:     rule.RuleTag,
		})
	}
	return ruleList
}

func (r *Router) pickRouteInternal(ctx routing.Context) (*Rule, routing.Context, error) {
	// Keep the snapshot immutable after releasing the lock. DNS lookups can
	// re-enter the router, so lookups cannot hold the table lock.
	r.mu.Lock()
	rules, strategy := r.rules, r.domainStrategy
	r.mu.Unlock()

	// SkipDNSResolve is set from DNS module.
	// the DOH remote server maybe a domain name,
	// this prevents cycle resolving dead loop
	skipDNSResolve := ctx.GetSkipDNSResolve()

	if strategy == Config_IpOnDemand && !skipDNSResolve {
		ctx = routing_dns.ContextWithDNSClient(ctx, r.dns)
	}

	for _, rule := range rules {
		if rule.Apply(ctx) {
			return rule, ctx, nil
		}
	}

	if strategy != Config_IpIfNonMatch || len(ctx.GetTargetDomain()) == 0 || skipDNSResolve {
		return nil, ctx, common.ErrNoClue
	}

	ctx = routing_dns.ContextWithDNSClient(ctx, r.dns)

	// Try applying rules again if we have IPs.
	for _, rule := range rules {
		if rule.Apply(ctx) {
			return rule, ctx, nil
		}
	}

	return nil, ctx, common.ErrNoClue
}

// Start implements common.Runnable.
func (r *Router) Start() error {
	return nil
}

// closeWebhooks closes all webhook notifiers in the current rule set.
func closeRuleWebhooks(rules []*Rule) {
	for _, rule := range rules {
		if rule.Webhook != nil {
			rule.Webhook.Close()
		}
	}
}

// Close implements common.Closable.
func (r *Router) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	closeRuleWebhooks(r.rules)
	return nil
}

// Type implements common.HasType.
func (*Router) Type() interface{} {
	return routing.RouterType()
}

// GetOutboundGroupTags implements routing.Route.
func (r *Route) GetOutboundGroupTags() []string {
	return r.outboundGroupTags
}

// GetOutboundTag implements routing.Route.
func (r *Route) GetOutboundTag() string {
	return r.outboundTag
}

func (r *Route) GetRuleTag() string {
	return r.ruleTag
}

func init() {
	common.Must(common.RegisterConfig((*Config)(nil), func(ctx context.Context, config interface{}) (interface{}, error) {
		r := new(Router)
		if err := core.RequireFeatures(ctx, func(d dns.Client, ohm outbound.Manager, dispatcher routing.Dispatcher) error {
			return r.Init(ctx, config.(*Config), d, ohm, dispatcher)
		}); err != nil {
			return nil, err
		}
		return r, nil
	}))
}
