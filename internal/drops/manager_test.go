package drops

import (
	"sync"
	"testing"
	"time"

	"kickautodrops/internal/kick"
	"kickautodrops/internal/log"
)

func TestMain(m *testing.M) {
	// Keep test output readable; manager methods log every credit.
	log.SetLogger(func(string, ...any) {})
	m.Run()
}

func testManager() *Manager {
	return NewManager(&kick.CampaignsResponse{Data: []kick.Campaign{
		{
			ID:       "rust-general",
			Name:     "Rust general drops",
			Status:   "active",
			Category: kick.Category{ID: 13, Name: "Rust"},
			Rewards: []kick.Reward{
				{ID: "r1", Name: "First Rust reward", RequiredUnits: 120},
				{ID: "r2", Name: "Second Rust reward", RequiredUnits: 240},
			},
		},
		{
			ID:       "other-general",
			Name:     "Other general drops",
			Status:   "active",
			Category: kick.Category{ID: 99, Name: "Other"},
			Rewards: []kick.Reward{
				{ID: "r3", Name: "Other reward", RequiredUnits: 30},
			},
		},
		{
			ID:       "rust-streamers",
			Name:     "Rust streamer drops",
			Status:   "active",
			Category: kick.Category{ID: 13, Name: "Rust"},
			Channels: []kick.Channel{{Slug: "alice"}},
			Rewards: []kick.Reward{
				{ID: "r4", Name: "Streamer reward", RequiredUnits: 60},
			},
		},
		{
			ID:       "expired-general",
			Name:     "Expired general drops",
			Status:   "expired",
			Category: kick.Category{ID: 13, Name: "Rust"},
			Rewards: []kick.Reward{
				{ID: "r5", Name: "Expired reward", RequiredUnits: 10},
			},
		},
	}})
}

func TestNewManagerClassifiesCategoryWideRewards(t *testing.T) {
	rewards := testManager().GetRewards()
	if len(rewards) != 4 {
		t.Fatalf("got %d rewards, want 4 (expired campaign must be skipped)", len(rewards))
	}
	for _, r := range rewards {
		switch r.ID {
		case "r1", "r2", "r3":
			if r.Type != 2 {
				t.Errorf("reward %s: type = %d, want 2 (general)", r.ID, r.Type)
			}
		case "r4":
			if r.Type != 1 {
				t.Errorf("reward %s: type = %d, want 1 (streamer)", r.ID, r.Type)
			}
		default:
			t.Errorf("unexpected reward %s", r.ID)
		}
	}
}

func TestGeneralCategoriesAndRemaining(t *testing.T) {
	m := testManager()

	categories := m.GeneralCategories()
	if len(categories) != 2 || categories[0] != 13 || categories[1] != 99 {
		t.Fatalf("categories = %v, want [13 99]", categories)
	}

	// Watching one Rust stream advances both Rust general rewards, so the
	// session must last until the longest unclaimed reward is done.
	if got, want := m.GeneralRemainingSeconds(13), 240*60; got != want {
		t.Errorf("Rust remaining = %d, want %d", got, want)
	}
	if got, want := m.GeneralRemainingSeconds(99), 30*60; got != want {
		t.Errorf("other remaining = %d, want %d", got, want)
	}

	m.rewards[0].Claimed = true
	if got, want := m.GeneralRemainingSeconds(13), 240*60; got != want {
		t.Errorf("Rust remaining after first reward claimed = %d, want %d", got, want)
	}
	m.rewards[1].Claimed = true
	if got := m.GeneralRemainingSeconds(13); got != 0 {
		t.Errorf("Rust remaining after all rewards claimed = %d, want 0", got)
	}
	if got := m.GeneralCategories(); len(got) != 1 || got[0] != 99 {
		t.Errorf("categories after Rust completed = %v, want [99]", got)
	}
}

func TestRecordGeneralProgressAdvancesEveryRewardInCategory(t *testing.T) {
	m := testManager()

	m.RecordGeneralProgress(13, 60) // one minute watched in a Rust stream

	byID := rewardMap(m)
	if got, want := byID["r1"].RemainingUnits, 119.0; got != want {
		t.Errorf("r1 remaining = %v, want %v", got, want)
	}
	if got, want := byID["r2"].RemainingUnits, 239.0; got != want {
		t.Errorf("r2 remaining = %v, want %v", got, want)
	}
	if got, want := byID["r3"].RemainingUnits, 30.0; got != want {
		t.Errorf("r3 (other category) remaining = %v, want %v", got, want)
	}
	if got, want := byID["r4"].RemainingUnits, 60.0; got != want {
		t.Errorf("r4 (streamer drop) remaining = %v, want %v", got, want)
	}
}

func TestRecordStreamerProgressDoesNotCreditGeneralRewards(t *testing.T) {
	m := testManager()

	m.RecordStreamerProgress("alice", 60)

	byID := rewardMap(m)
	if got, want := byID["r4"].RemainingUnits, 59.0; got != want {
		t.Errorf("r4 remaining = %v, want %v", got, want)
	}
	for _, id := range []string{"r1", "r2", "r3"} {
		if byID[id].RemainingUnits != byID[id].RequiredUnits {
			t.Errorf("%s was credited by a streamer-specific session", id)
		}
	}
}

func TestCollectUsernamesIncludesCampaignCategory(t *testing.T) {
	targets := testManager().CollectUsernames()
	if len(targets) != 1 {
		t.Fatalf("got %d targets, want 1", len(targets))
	}
	if targets[0].Username != "alice" || targets[0].CategoryID != 13 {
		t.Errorf("target = %+v, want alice in category 13", targets[0])
	}
}

func TestSyncFromServerSkipsClaimedGeneralRewards(t *testing.T) {
	m := testManager()
	progress := &kick.DropsProgressResponse{Data: []kick.CampaignProgress{
		{
			ID: "rust-general",
			Rewards: []kick.RewardProgress{
				{ID: "r1", Progress: 1, Claimed: true},
				{ID: "r2", Progress: 0.25, Claimed: false},
			},
		},
	}}

	if err := m.SyncFromServer(progress, nil, nil); err != nil {
		t.Fatalf("SyncFromServer: %v", err)
	}
	if got, want := rewardMap(m)["r2"].RemainingUnits, 180.0; got != want {
		t.Errorf("r2 remaining = %v, want %v", got, want)
	}
	if got, want := m.GeneralRemainingSeconds(13), 180*60; got != want {
		t.Errorf("Rust remaining = %d, want %d", got, want)
	}
	// r1 is claimed, so it must not keep the general loop running at zero.
	if got := m.GeneralRemainingSeconds(13); got == 0 {
		t.Error("claimed reward was counted as remaining work")
	}
}

func TestUpdateFromCampaignsAddsAndRemovesRewards(t *testing.T) {
	m := testManager()
	m.rewards[0].RemainingUnits = 42.5
	m.rewards[0].Claimed = true

	fresh := &kick.CampaignsResponse{Data: []kick.Campaign{
		{
			ID:       "rust-general",
			Name:     "Rust general drops",
			Status:   "active",
			Category: kick.Category{ID: 13, Name: "Rust"},
			Rewards: []kick.Reward{
				{ID: "r1", Name: "First Rust reward", RequiredUnits: 120},
				{ID: "r6", Name: "Brand new reward", RequiredUnits: 45},
			},
		},
		{
			ID:       "new-streamers",
			Name:     "New streamer drops",
			Status:   "active",
			Category: kick.Category{ID: 13, Name: "Rust"},
			Channels: []kick.Channel{{Slug: "bob"}},
			Rewards: []kick.Reward{
				{ID: "r7", Name: "New streamer reward", RequiredUnits: 30},
			},
		},
		{
			ID:       "expired-general",
			Name:     "Expired drops",
			Status:   "expired",
			Category: kick.Category{ID: 13, Name: "Rust"},
			Rewards: []kick.Reward{
				{ID: "r8", Name: "Expired reward", RequiredUnits: 10},
			},
		},
	}}

	added, removed := m.UpdateFromCampaigns(fresh)
	if added != 2 {
		t.Errorf("added = %d, want 2", added)
	}
	if removed != 3 {
		t.Errorf("removed = %d, want 3 (r2, other-general and rust-streamers ended)", removed)
	}

	byID := rewardMap(m)
	if len(byID) != 3 {
		t.Fatalf("got %d rewards, want 3: %v", len(byID), byID)
	}
	if byID["r1"].RemainingUnits != 42.5 || !byID["r1"].Claimed {
		t.Errorf("r1 lost its local state: %+v", byID["r1"])
	}
	if byID["r6"].RemainingUnits != 45 || byID["r6"].Claimed {
		t.Errorf("new reward r6 not initialized: %+v", byID["r6"])
	}
	if byID["r7"].Type != 1 || len(byID["r7"].Usernames) != 1 || byID["r7"].Usernames[0] != "bob" {
		t.Errorf("new streamer reward r7 not classified: %+v", byID["r7"])
	}
	for _, id := range []string{"r2", "r3", "r4", "r8"} {
		if _, ok := byID[id]; ok {
			t.Errorf("reward %s should have been removed", id)
		}
	}
}

func TestManagerConcurrentRefreshAndProgress(t *testing.T) {
	m := testManager()
	fresh := &kick.CampaignsResponse{Data: []kick.Campaign{{
		ID:       "rust-general",
		Status:   "active",
		Category: kick.Category{ID: 13, Name: "Rust"},
		Rewards:  []kick.Reward{{ID: "r1", Name: "First Rust reward", RequiredUnits: 120}},
	}}}

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				m.UpdateFromCampaigns(fresh)
				m.RecordGeneralProgress(13, 60)
				m.RecordStreamerProgress("alice", 60)
				_ = m.GeneralCategories()
				_ = m.GetRewards()
			}
		}()
	}
	wg.Wait()
}

func TestImpossibleDeadlineDropsSkipped(t *testing.T) {
	now := time.Now()
	m := NewManager(&kick.CampaignsResponse{Data: []kick.Campaign{
		{
			ID:       "streamer-feasible",
			Name:     "Feasible streamer drop",
			Status:   "active",
			Category: kick.Category{ID: 3, Name: "Fortnite"},
			Channels: []kick.Channel{{Slug: "short-streamer"}},
			EndsAt:   now.Add(2 * time.Hour),
			Rewards:  []kick.Reward{{ID: "sf", Name: "Short drop", RequiredUnits: 60}},
		},
		{
			ID:       "streamer-impossible",
			Name:     "Long NaviGang drop",
			Status:   "active",
			Category: kick.Category{ID: 261, Name: "Special Events"},
			Channels: []kick.Channel{{Slug: "westcol"}},
			EndsAt:   now.Add(17 * time.Hour),
			Rewards:  []kick.Reward{{ID: "si", Name: "30 hour drop", RequiredUnits: 1800}},
		},
		{
			ID:       "general-impossible",
			Name:     "Short-lived long general drop",
			Status:   "active",
			Category: kick.Category{ID: 40, Name: "Long"},
			EndsAt:   now.Add(2 * time.Hour),
			Rewards:  []kick.Reward{{ID: "gi", Name: "Too long", RequiredUnits: 600}},
		},
		{
			ID:       "general-mixed",
			Name:     "Mixed general drop",
			Status:   "active",
			Category: kick.Category{ID: 50, Name: "Mixed"},
			EndsAt:   now.Add(2 * time.Hour),
			Rewards: []kick.Reward{
				{ID: "gm-slow", Name: "Impossible reward", RequiredUnits: 1800},
				{ID: "gm-fast", Name: "Feasible reward", RequiredUnits: 60},
			},
		},
	}})

	targets := m.CollectUsernames()
	if len(targets) != 1 || targets[0].Username != "short-streamer" {
		t.Fatalf("targets = %+v, want only short-streamer", targets)
	}

	categories := m.GeneralCategories()
	if len(categories) != 1 || categories[0] != 50 {
		t.Fatalf("categories = %v, want [50]", categories)
	}
	if got, want := m.GeneralRemainingSeconds(50), 60*60; got != want {
		t.Errorf("mixed category remaining = %d, want %d (impossible reward must not extend the watch)", got, want)
	}
	if got, want := m.GeneralRemainingSeconds(40), 0; got != want {
		t.Errorf("impossible category remaining = %d, want %d", got, want)
	}
}

func TestExpiredCampaignRewardsAreSkippedEvenIfStatusIsStale(t *testing.T) {
	m := NewManager(&kick.CampaignsResponse{Data: []kick.Campaign{{
		ID:       "stale",
		Name:     "Stale active campaign",
		Status:   "active",
		Category: kick.Category{ID: 13, Name: "Rust"},
		Channels: []kick.Channel{{Slug: "alice"}},
		EndsAt:   time.Now().Add(-time.Minute),
		Rewards:  []kick.Reward{{ID: "stale-r", Name: "Expired reward", RequiredUnits: 30}},
	}}})

	if targets := m.CollectUsernames(); len(targets) != 0 {
		t.Errorf("targets = %+v, want none for an ended campaign", targets)
	}
	if categories := m.GeneralCategories(); len(categories) != 0 {
		t.Errorf("categories = %v, want none for an ended campaign", categories)
	}
}

func TestTotalRemainingCountsConcurrentDropsOnceAndSkipsImpossible(t *testing.T) {
	now := time.Now()
	m := NewManager(&kick.CampaignsResponse{Data: []kick.Campaign{
		{
			ID:       "rust-general-a",
			Name:     "Rust A",
			Status:   "active",
			Category: kick.Category{ID: 13, Name: "Rust"},
			EndsAt:   now.Add(48 * time.Hour),
			Rewards: []kick.Reward{
				{ID: "ra", Name: "A", RequiredUnits: 120},
				{ID: "rb", Name: "B", RequiredUnits: 240},
			},
		},
		{
			ID:       "rust-general-b",
			Name:     "Rust B",
			Status:   "active",
			Category: kick.Category{ID: 13, Name: "Rust"},
			EndsAt:   now.Add(48 * time.Hour),
			Rewards: []kick.Reward{
				{ID: "rc", Name: "C", RequiredUnits: 300},
			},
		},
		{
			ID:       "streamer-a",
			Name:     "Streamer A",
			Status:   "active",
			Category: kick.Category{ID: 13, Name: "Rust"},
			Channels: []kick.Channel{{Slug: "alice"}},
			EndsAt:   now.Add(48 * time.Hour),
			Rewards: []kick.Reward{
				{ID: "sa", Name: "SA", RequiredUnits: 60},
				{ID: "sb", Name: "SB", RequiredUnits: 120},
			},
		},
		{
			ID:       "streamer-b",
			Name:     "Streamer B",
			Status:   "active",
			Category: kick.Category{ID: 13, Name: "Rust"},
			Channels: []kick.Channel{{Slug: "bob"}},
			EndsAt:   now.Add(48 * time.Hour),
			Rewards: []kick.Reward{
				{ID: "sc", Name: "SC", RequiredUnits: 90},
			},
		},
		{
			ID:       "impossible-general",
			Name:     "Impossible general",
			Status:   "active",
			Category: kick.Category{ID: 99, Name: "Other"},
			EndsAt:   now.Add(2 * time.Hour),
			Rewards:  []kick.Reward{{ID: "ig", Name: "IG", RequiredUnits: 600}},
		},
		{
			ID:       "impossible-streamer",
			Name:     "Impossible streamer",
			Status:   "active",
			Category: kick.Category{ID: 261, Name: "Special Events"},
			Channels: []kick.Channel{{Slug: "westcol"}},
			EndsAt:   now.Add(17 * time.Hour),
			Rewards:  []kick.Reward{{ID: "is", Name: "IS", RequiredUnits: 1800}},
		},
	}})

	// Rust type 2: max(120, 240, 300) = 300 min.
	// Streamer campaigns: max(60,120) + 90 = 210 min.
	// Impossible rewards are excluded. Total = 510 min = 30600 s.
	if got, want := m.TotalRemainingSeconds(), 30600; got != want {
		t.Errorf("TotalRemainingSeconds = %d, want %d", got, want)
	}
}

func rewardMap(m *Manager) map[string]*TrackedReward {
	out := make(map[string]*TrackedReward, len(m.rewards))
	for i := range m.rewards {
		out[m.rewards[i].ID] = &m.rewards[i]
	}
	return out
}
