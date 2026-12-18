package drops

import (
	"math"
	"sort"
	"time"

	"kickautodrops/internal/kick"
	"kickautodrops/internal/log"
)

// claimBuffer is the extra time a watch session adds to allow the last
// progress update to reach the server and be claimed. A drop that needs more
// time than the campaign has left cannot be completed, so it is skipped.
const claimBuffer = 2 * time.Minute

// ---- Campaign refresh ----

// UpdateFromCampaigns merges a fresh campaign list into the manager so drops
// that appear later are farmed without a restart. Progress and claim state of
// rewards that are still present are preserved; rewards whose campaign ended
// are dropped. It returns the number of rewards added and removed.
func (m *Manager) UpdateFromCampaigns(campaigns *kick.CampaignsResponse) (added, removed int) {
	fresh := rewardsFromCampaigns(campaigns)
	freshIDs := make(map[string]bool, len(fresh))
	for _, r := range fresh {
		freshIDs[r.ID] = true
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	updated := make([]TrackedReward, 0, len(fresh))
	for _, r := range fresh {
		if old, ok := m.rewardByIDLocked(r.ID); ok {
			r.RemainingUnits = old.RemainingUnits
			r.Claimed = old.Claimed
		} else {
			added++
		}
		updated = append(updated, r)
	}

	for _, r := range m.rewards {
		if !freshIDs[r.ID] {
			removed++
		}
	}

	m.rewards = updated
	return added, removed
}

// rewardByIDLocked looks up a reward; the caller must hold m.mu.
func (m *Manager) rewardByIDLocked(id string) (TrackedReward, bool) {
	for _, r := range m.rewards {
		if r.ID == id {
			return r, true
		}
	}
	return TrackedReward{}, false
}

// ---- Collect usernames ----

// canFinishBeforeEnd reports whether remainingMinutes of watch time plus the
// claim buffer fit before the campaign ends. Campaigns without an end date
// (zero time) are assumed to be feasible.
func CanFinishBeforeEnd(remainingMinutes float64, endsAt time.Time, now time.Time) bool {
	if endsAt.IsZero() {
		return true
	}
	if remainingMinutes <= 0 {
		return now.Before(endsAt)
	}
	needed := time.Duration((remainingMinutes + claimBuffer.Minutes()) * float64(time.Minute))
	return now.Add(needed).Before(endsAt)
}

// CollectUsernames returns all type-1 (streamer) targets that still have
// remaining time and can be completed before their campaign ends.
func (m *Manager) CollectUsernames() []StreamerTarget {
	m.mu.RLock()
	defer m.mu.RUnlock()

	now := time.Now()
	var targets []StreamerTarget

	for _, r := range m.rewards {
		if r.Type != 1 || len(r.Usernames) == 0 || r.Claimed || r.RemainingUnits <= 0 {
			continue
		}
		if !CanFinishBeforeEnd(r.RemainingUnits, r.EndsAt, now) {
			continue
		}
		for _, username := range r.Usernames {
			targets = append(targets, StreamerTarget{
				Username:        username,
				RequiredSeconds: int(r.RemainingUnits * 60),
				Claimed:         r.Claimed,
				CategoryID:      r.CategoryID,
			})
		}
	}

	return targets
}

// ---- Category-wide (type 2) queries ----

// GeneralCategories returns the IDs of categories that still have at least one
// unclaimed category-wide reward that can be finished before its campaign
// ends. This is what general mode should farm: the category belongs to the
// campaign, not to a CLI flag.
func (m *Manager) GeneralCategories() []int {
	m.mu.RLock()
	defer m.mu.RUnlock()

	now := time.Now()
	seen := make(map[int]bool)
	var categories []int
	for _, r := range m.rewards {
		if r.Type != 2 || r.Claimed || r.CategoryID == 0 || seen[r.CategoryID] || r.RemainingUnits <= 0 {
			continue
		}
		if !CanFinishBeforeEnd(r.RemainingUnits, r.EndsAt, now) {
			continue
		}
		seen[r.CategoryID] = true
		categories = append(categories, r.CategoryID)
	}
	sort.Ints(categories)
	return categories
}

// GeneralRemainingSeconds returns how long to keep watching a stream in the
// given category. Watching one category-wide stream advances every unclaimed
// reward in that category, so we must wait for the one that needs the most
// time instead of only looking at the first reward.
func (m *Manager) GeneralRemainingSeconds(categoryID int) int {
	m.mu.RLock()
	defer m.mu.RUnlock()

	now := time.Now()
	var remaining float64
	for _, r := range m.rewards {
		if r.Type != 2 || r.Claimed || r.RemainingUnits <= 0 {
			continue
		}
		if categoryID != 0 && r.CategoryID != categoryID {
			continue
		}
		if !CanFinishBeforeEnd(r.RemainingUnits, r.EndsAt, now) {
			continue
		}
		if r.RemainingUnits > remaining {
			remaining = r.RemainingUnits
		}
	}
	return int(remaining * 60)
}

// ---- Record progress ----

// RecordGeneralProgress credits a category-wide watch session to every
// unclaimed type-2 reward in that category. It never touches rewards from
// other categories or streamer-specific rewards.
func (m *Manager) RecordGeneralProgress(categoryID int, watchedSeconds int) {
	m.mu.Lock()
	defer m.mu.Unlock()

	watchedMinutes := round(float64(watchedSeconds)/60.0, 1)
	credited := 0

	for i := range m.rewards {
		r := &m.rewards[i]
		if r.Type != 2 || r.Claimed || r.RemainingUnits <= 0 {
			continue
		}
		if categoryID != 0 && r.CategoryID != categoryID {
			continue
		}
		old := r.RemainingUnits
		r.RemainingUnits = round(math.Max(0, old-watchedMinutes), 1)
		credited++
		log.Printf("  [Progress] General %s (category %d): %.1f → %.1f min remaining (-%.1f min watched)\n",
			r.Name, r.CategoryID, old, r.RemainingUnits, watchedMinutes)
	}

	if credited == 0 {
		log.Printf("⚠️ No unclaimed general rewards in category %d to credit\n", categoryID)
	}
}

// RecordStreamerProgress credits a streamer-specific watch session to the
// type-1 rewards that contain the username. It never falls back to general
// rewards: those have their own category and are farmed separately.
func (m *Manager) RecordStreamerProgress(username string, watchedSeconds int) {
	m.mu.Lock()
	defer m.mu.Unlock()

	watchedMinutes := round(float64(watchedSeconds)/60.0, 1)
	credited := 0

	for i := range m.rewards {
		r := &m.rewards[i]
		if r.Type != 1 || r.Claimed || !contains(r.Usernames, username) {
			continue
		}
		old := r.RemainingUnits
		r.RemainingUnits = round(math.Max(0, old-watchedMinutes), 1)
		credited++
		log.Printf("  [Progress] %s: %.1f → %.1f min remaining (-%.1f min watched)\n",
			username, old, r.RemainingUnits, watchedMinutes)
	}

	if credited == 0 {
		log.Printf("⚠️ %s is not part of any streamer-specific drop\n", username)
	}
}

// ---- Sync from server ----

// SyncFromServer fetches the current progress from the server and auto-claims
// any fully-progressed rewards. Updates the Manager's claim state and
// RemainingUnits in place so the TUI tree shows accurate progress.
func (m *Manager) SyncFromServer(progress *kick.DropsProgressResponse, client *kick.Client, cookies map[string]string) error {
	// Hold the lock across the sync so a campaign refresh or a progress writer
	// cannot change a reward while it is being claimed and updated.
	m.mu.Lock()
	defer m.mu.Unlock()

	// Index manager rewards by ID for fast lookup
	byID := make(map[string]*TrackedReward, len(m.rewards))
	for i := range m.rewards {
		byID[m.rewards[i].ID] = &m.rewards[i]
	}

	serverClaimed := make(map[string]bool)

	for _, campaign := range progress.Data {
		if campaign.Status == "expired" {
			continue
		}

		log.Printf("  Campaign: %s (ID: %s) [Status: %s]\n",
			campaign.Name, campaign.ID, campaign.Status)

		for _, reward := range campaign.Rewards {
			log.Printf("    Reward: %s (progress=%.1f, claimed=%v)\n",
				reward.Name, reward.Progress, reward.Claimed)

			// Sync RemainingUnits from server progress
			if local := byID[reward.ID]; local != nil {
				oldRemaining := local.RemainingUnits
				// Server progress is 0.0–1.0; compute remaining minutes
				local.RemainingUnits = round(local.RequiredUnits*(1.0-reward.Progress), 1)
				if local.RemainingUnits != oldRemaining {
					log.Printf("    → Synced progress: %.1f → %.1f min remaining (%.0f%%)\n",
						oldRemaining, local.RemainingUnits, reward.Progress*100)
				}
			}

			if reward.Progress >= 1 && !reward.Claimed {
				log.Printf("    → Progress is 100%% and reward is unclaimed! Attempting to claim...\n")
				claimResult, err := client.ClaimDropReward(reward.ID, campaign.ID, cookies)
				if err != nil {
					log.Printf("    ✗ Failed to claim %s: %v\n", reward.Name, err)
				} else if claimResult.Message == "Success" {
					serverClaimed[reward.ID] = true
					log.Printf("    ✓ Claimed: %s\n", reward.Name)
				} else {
					log.Printf("    ✗ Failed: %s (message: %s)\n", reward.Name, claimResult.Message)
				}
			} else if reward.Claimed && reward.Progress >= 1 {
				log.Printf("    → Already claimed on server, marking locally\n")
				serverClaimed[reward.ID] = true
			} else if reward.Progress < 1 {
				log.Printf("    → Progress %.0f%% complete, need 100%% before claiming\n", reward.Progress*100)
			}
		}
	}

	updated := 0
	for i := range m.rewards {
		r := &m.rewards[i]
		if serverClaimed[r.ID] && !r.Claimed {
			r.Claimed = true
			updated++
			log.Printf("  → Marked reward %s as claimed locally\n", r.ID)
		}
	}

	log.Printf("\n  → Sync complete: %d rewards updated\n", updated)
	return nil
}

// TotalRemainingSeconds estimates how much watch time is needed to finish all
// unclaimed drops that can still be completed before their campaign ends.
// Category-wide (type 2) rewards in the same category advance together, so
// only the longest one counts. Streamer-specific (type 1) rewards in the same
// campaign also advance together, so campaigns are added separately.
func (m *Manager) TotalRemainingSeconds() int {
	m.mu.RLock()
	defer m.mu.RUnlock()

	now := time.Now()
	generalByCategory := make(map[int]float64)
	streamerByCampaign := make(map[string]float64)

	for _, r := range m.rewards {
		if r.Claimed || r.RemainingUnits <= 0 {
			continue
		}
		if !CanFinishBeforeEnd(r.RemainingUnits, r.EndsAt, now) {
			continue
		}

		switch r.Type {
		case 2:
			if r.RemainingUnits > generalByCategory[r.CategoryID] {
				generalByCategory[r.CategoryID] = r.RemainingUnits
			}
		case 1:
			if r.RemainingUnits > streamerByCampaign[r.CampaignID] {
				streamerByCampaign[r.CampaignID] = r.RemainingUnits
			}
		}
	}

	var totalMinutes float64
	for _, minutes := range generalByCategory {
		totalMinutes += minutes
	}
	for _, minutes := range streamerByCampaign {
		totalMinutes += minutes
	}
	return int(totalMinutes * 60)
}

// GetRewards returns a snapshot of all tracked rewards.
// The TUI uses this to build the drops tree with live progress/claim status.
func (m *Manager) GetRewards() []TrackedReward {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]TrackedReward, len(m.rewards))
	copy(out, m.rewards)
	return out
}

// ---- Helpers ----

func round(val float64, decimals int) float64 {
	pow := math.Pow(10, float64(decimals))
	return math.Round(val*pow) / pow
}

func contains(slice []string, s string) bool {
	for _, v := range slice {
		if v == s {
			return true
		}
	}
	return false
}
