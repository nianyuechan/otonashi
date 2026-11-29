package app

import (
	"context"

	pluginmanager "github.com/nianyuechan/otonashi/Otonashi/internal/plugin"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/stats"
)

// statsProvider adapts the core collector to the stats plugin's read-only view.
// It is the only place that knows both sides, so the plugin stays free of
// internal imports and the engine stays free of presentation details.
type statsProvider struct {
	app *App
}

func (p statsProvider) Snapshot(ctx context.Context, window stats.Window, scope stats.Scope) (stats.Snapshot, error) {
	snapshot := stats.Snapshot{Window: window}
	if p.app == nil || p.app.triggerStats == nil {
		return snapshot, nil
	}
	coreWindow := coreTriggerWindow(window)
	totalCounts, err := p.app.triggerStats.Bucket(ctx, pluginmanager.TriggerWindowTotal, scope.AccountID, scope.GroupID)
	if err != nil {
		return snapshot, err
	}
	windowCounts, err := p.app.triggerStats.Bucket(ctx, coreWindow, scope.AccountID, scope.GroupID)
	if err != nil {
		return snapshot, err
	}
	catalog := p.catalog()
	snapshot.Total = sumTriggerCounts(totalCounts)
	snapshot.WindowCount = sumTriggerCounts(windowCounts)
	snapshot.Entries = make([]stats.Entry, 0, len(windowCounts))
	for _, count := range windowCounts {
		meta := catalog[count.PluginID+"|"+count.RuleID]
		entry := stats.Entry{
			PluginID: count.PluginID, PluginName: meta.pluginName, RuleID: count.RuleID,
			Stage: stats.Stage(count.Stage), Description: meta.description, Count: count.Count,
		}
		if entry.Count > snapshot.Max {
			snapshot.Max = entry.Count
		}
		snapshot.Entries = append(snapshot.Entries, entry)
	}
	return snapshot, nil
}

func (p statsProvider) Overview() stats.Overview {
	if p.app == nil {
		return stats.Overview{}
	}
	summary := p.app.triggerStats.Status()
	return stats.Overview{
		Failed: summary.Failed, Denied: summary.Denied, Cooldown: summary.Cooldown,
		Plugins: len(summary.Plugins),
	}
}

type ruleMeta struct {
	pluginName  string
	description string
}

// catalog reads the live dispatch metadata once per query. Rules that were
// unloaded simply lose their description and fall back to the readable id.
func (p statsProvider) catalog() map[string]ruleMeta {
	catalog := make(map[string]ruleMeta, 32)
	if p.app == nil || p.app.plugins == nil {
		return catalog
	}
	for _, info := range p.app.plugins.RuleInfos() {
		catalog[info.PluginID+"|"+info.RuleID] = ruleMeta{
			pluginName: info.PluginDescription, description: info.Description,
		}
	}
	return catalog
}

func coreTriggerWindow(window stats.Window) pluginmanager.TriggerWindow {
	switch window {
	case stats.WindowTotal:
		return pluginmanager.TriggerWindowTotal
	case stats.WindowMonth:
		return pluginmanager.TriggerWindowMonth
	default:
		return pluginmanager.TriggerWindowDay
	}
}

func sumTriggerCounts(counts []pluginmanager.TriggerCount) uint64 {
	var total uint64
	for _, count := range counts {
		total += count.Count
	}
	return total
}
