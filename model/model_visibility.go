package model

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	hostreasoning "github.com/QuantumNous/new-api/setting/reasoning"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Use public model names, independent of metadata, channel IDs and upstream mappings.
// Removing metadata or resyncing a vendor must never make a restricted model public.
const modelVisibilityOption = "ModelVisibility"

type ModelVisibility struct {
	Mode   string   `json:"mode"`
	Groups []string `json:"groups,omitempty"`
}

type VisibilityPolicy struct {
	rules       map[string]ModelVisibility
	folded      map[string]ModelVisibility
	unavailable bool
	raw         string
}

var visibilityMutex sync.Mutex
var modelVisibility atomic.Pointer[VisibilityPolicy]
var publicModels = &VisibilityPolicy{}

func CurrentModelVisibility() *VisibilityPolicy {
	if p := modelVisibility.Load(); p != nil {
		return p
	}
	return publicModels
}

func (p *VisibilityPolicy) rule(name string) ModelVisibility {
	if p.unavailable {
		return ModelVisibility{Mode: "hidden"}
	}
	if rule, ok := p.rules[name]; ok {
		return rule
	}
	return ModelVisibility{Mode: "public"}
}

func (p *VisibilityPolicy) allowsName(name, userGroup string) bool {
	rule := p.rule(name)
	if rule.Mode == "public" && p.folded != nil {
		if fallback, ok := p.folded[strings.ToLower(strings.TrimSpace(name))]; ok {
			rule = fallback
		}
	}
	switch rule.Mode {
	case "public":
		return true
	case "authenticated":
		return userGroup != ""
	case "groups":
		return userGroup != "" && slices.Contains(rule.Groups, userGroup)
	default:
		return false
	}
}

// Apply both the requested name and the fallback used by channel selection.
// Never use the token's routing group to grant access.
func (p *VisibilityPolicy) Allows(name, userGroup string) bool {
	if p.unavailable {
		return false
	}
	if len(p.rules) == 0 {
		return true
	}
	if !p.allowsName(name, userGroup) {
		return false
	}
	base := hostreasoning.BaseModelName(name)
	if base != name && !p.allowsName(base, userGroup) {
		return false
	}
	routingName := ratio_setting.FormatMatchingModelName(base)
	return routingName == base || p.allowsName(routingName, userGroup)
}

var ErrModelAccessDenied = errors.New("model access denied")

// ResolveModelMapping checks every hop, including intermediate aliases. Use the
// same resolver for channel admission and for the actual upstream request.
func (p *VisibilityPolicy) ResolveModelMapping(name, userGroup, mapping string) (string, error) {
	if !p.Allows(name, userGroup) {
		return "", ErrModelAccessDenied
	}
	if mapping == "" || mapping == "{}" {
		return name, nil
	}
	var targets map[string]string
	if err := common.UnmarshalJsonStr(mapping, &targets); err != nil {
		return "", errors.New("unmarshal_model_mapping_failed")
	}
	visited := make(map[string]bool)
	for {
		next := targets[name]
		if next == "" {
			next = targets[hostreasoning.BaseModelName(name)]
		}
		if next == "" || next == name {
			return name, nil
		}
		if visited[next] {
			return "", errors.New("model_mapping_contains_cycle")
		}
		if !p.Allows(next, userGroup) {
			return "", ErrModelAccessDenied
		}
		visited[name] = true
		name = next
	}
}

// Leave mapping configuration errors to the protocol handler as before.
func (p *VisibilityPolicy) AllowsChannelModel(name, userGroup, mapping string) bool {
	if len(p.rules) == 0 {
		return !p.unavailable
	}
	_, err := p.ResolveModelMapping(name, userGroup, mapping)
	return !errors.Is(err, ErrModelAccessDenied)
}

func parseVisibility(raw string) (*VisibilityPolicy, error) {
	p := &VisibilityPolicy{raw: raw}
	if err := common.UnmarshalJsonStr(raw, &p.rules); err != nil || p.rules == nil {
		return nil, errors.New("invalid model visibility configuration")
	}
	return p, nil
}

// MySQL may match an ability despite case differences or trailing spaces.
// Keep original names for administration and reject ambiguous alternate spellings.
func (p *VisibilityPolicy) publish() {
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) && len(p.rules) > 0 {
		p.folded = make(map[string]ModelVisibility, len(p.rules))
		for name, rule := range p.rules {
			key := strings.ToLower(name)
			if _, exists := p.folded[key]; exists {
				rule = ModelVisibility{Mode: "hidden"}
			}
			p.folded[key] = rule
		}
	}
	modelVisibility.Store(p)
}

// Called under visibilityMutex, including during full option reloads.
func loadModelVisibility(raw string) error {
	if raw != "" && CurrentModelVisibility().raw == raw {
		return nil
	}
	p, err := parseVisibility(raw)
	if err != nil {
		modelVisibility.Store(&VisibilityPolicy{unavailable: true})
		return err
	}
	p.publish()
	return nil
}

func UpdateModelVisibility(names []string, rule ModelVisibility) error {
	if len(names) == 0 || len(names) > 1000 {
		return common.NewMessage("Invalid parameters")
	}
	for _, name := range names {
		if name == "" || strings.TrimSpace(name) != name || len(name) > 1024 {
			return common.NewMessage("Invalid parameters")
		}
	}
	switch rule.Mode {
	case "public", "authenticated", "hidden":
		if len(rule.Groups) != 0 {
			return common.NewMessage("Invalid parameters")
		}
	case "groups":
		if len(rule.Groups) == 0 {
			return common.NewMessage("Invalid parameters")
		}
		for _, group := range rule.Groups {
			if group == "" || group == "auto" || strings.TrimSpace(group) != group || !ratio_setting.ContainsGroupRatio(group) {
				return common.NewMessage("Invalid parameters")
			}
		}
		rule.Groups = slices.Clone(rule.Groups)
		slices.Sort(rule.Groups)
		rule.Groups = slices.Compact(rule.Groups)
	default:
		return common.NewMessage("Invalid parameters")
	}

	visibilityMutex.Lock()
	defer visibilityMutex.Unlock()
	var next *VisibilityPolicy
	err := DB.Transaction(func(tx *gorm.DB) error {
		// Establish the lock target even for concurrent first writes on different nodes.
		option := Option{Key: modelVisibilityOption, Value: "{}"}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&option).Error; err != nil {
			return err
		}
		if err := lockForUpdate(tx).First(&option).Error; err != nil {
			return err
		}
		p, err := parseVisibility(option.Value)
		if err != nil {
			return err
		}
		for _, name := range names {
			if rule.Mode == "public" {
				delete(p.rules, name)
			} else {
				p.rules[name] = rule
			}
		}
		encoded, err := common.Marshal(p.rules)
		if err != nil {
			return err
		}
		p.raw = string(encoded)
		if err := tx.Model(&option).Update("value", p.raw).Error; err != nil {
			return err
		}
		next = p
		return bumpSyncTopic(tx, SyncTopicOptions)
	})
	if err == nil {
		next.publish()
	}
	return err
}
