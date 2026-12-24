package items

import (
	"strings"
	"testing"
)

// A marketplace is "not offered" only when no host offers a plugin from it.
func TestMarketplaceFollowsAPluginOfAnyHost(t *testing.T) {
	w := newWorld(t)
	market := js(obj{"market": obj{"source": obj{"source": "github", "repo": "example/market"}}})
	w.mirror("fedora", "plugins/installed_plugins.json", js(obj{"version": 2, "plugins": obj{"tool@market": arr{obj{"scope": "user"}}}}))
	w.mirror("fedora", "plugins/known_marketplaces.json", market)
	w.settings("fedora", obj{"enabledPlugins": obj{"tool@market": true}})
	w.mirror("fedora-root", "plugins/known_marketplaces.json", market)
	p := w.want("plugin:tool@market", "ask new")
	if !contains(partIDs(p), "marketplace:market") {
		t.Errorf("parts = %v", partIDs(p))
	}
	w.notListed("marketplace:market")
	for _, it := range w.diff(Filter{}) {
		if strings.Contains(it.Why, "no plugin from it is offered") {
			t.Errorf("%s says %q while plugin:tool@market is offered", it.ID, it.Why)
		}
	}
	// One decision on the plugin records the marketplace of both hosts.
	w.decide("plugin:tool@market", DecisionDeclined)
	keys := strings.Join(w.decisionKeys(), " ")
	for _, want := range []string{"marketplace:market@fedora", "marketplace:market@fedora-root", "plugin:tool@market@fedora"} {
		if !strings.Contains(keys, want) {
			t.Errorf("decision keys %q lack %s", keys, want)
		}
	}
	if sum := w.summary(); sum.Total != 0 || sum.Info != 0 {
		t.Errorf("after the decline: %+v", sum)
	}
}
