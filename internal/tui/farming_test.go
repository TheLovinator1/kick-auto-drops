package tui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"kickautodrops/internal/drops"
	"kickautodrops/internal/kick"
)

func TestParsePriority(t *testing.T) {
	tests := []struct {
		in      string
		want    []int
		wantErr bool
	}{
		{in: "", want: nil},
		{in: "13", want: []int{13}},
		{in: " 13, 42 ,13,,7 ", want: []int{13, 42, 7}},
		{in: "abc", wantErr: true},
		{in: "13,-1", wantErr: true},
		{in: "0", wantErr: true},
	}

	for _, tt := range tests {
		got, err := ParsePriority(tt.in)
		if (err != nil) != tt.wantErr {
			t.Errorf("ParsePriority(%q) error = %v, wantErr %v", tt.in, err, tt.wantErr)
			continue
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("ParsePriority(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestPrioritizeCategories(t *testing.T) {
	categories := []int{5, 13, 42, 99}

	if got := prioritizeCategories(categories, nil); !slices.Equal(got, categories) {
		t.Errorf("without priority = %v, want %v", got, categories)
	}

	got := prioritizeCategories(categories, []int{42, 13})
	if want := []int{42, 13, 5, 99}; !slices.Equal(got, want) {
		t.Errorf("prioritized = %v, want %v", got, want)
	}
	// Input must not be mutated: the refresh loop reuses the manager's data.
	if !slices.Equal(categories, []int{5, 13, 42, 99}) {
		t.Errorf("input was mutated: %v", categories)
	}
}

func TestPrioritizeStreamerTargets(t *testing.T) {
	targets := []drops.StreamerTarget{
		{Username: "five", CategoryID: 5},
		{Username: "rust-a", CategoryID: 13},
		{Username: "forty-two", CategoryID: 42},
		{Username: "rust-b", CategoryID: 13},
	}

	got := prioritizeStreamerTargets(targets, []int{13, 42})
	want := []string{"rust-a", "rust-b", "forty-two", "five"}
	if len(got) != len(want) {
		t.Fatalf("got %d targets, want %d", len(got), len(want))
	}
	for i, target := range got {
		if target.Username != want[i] {
			t.Errorf("target %d = %s, want %s", i, target.Username, want[i])
		}
	}
}

func TestOrderStreamerTargetsShortestFirstHonorsPriority(t *testing.T) {
	targets := []drops.StreamerTarget{
		{Username: "long-rust", CategoryID: 13, RequiredSeconds: 240 * 60},
		{Username: "other", CategoryID: 5, RequiredSeconds: 120 * 60},
		{Username: "short-rust", CategoryID: 13, RequiredSeconds: 60 * 60},
		{Username: "short-fortnite", CategoryID: 42, RequiredSeconds: 30 * 60},
	}

	got := orderStreamerTargets(targets, nil)
	want := []string{"short-fortnite", "short-rust", "other", "long-rust"}
	for i, name := range want {
		if got[i].Username != name {
			t.Fatalf("without priority: %v, want %v", usernamesOf(got), want)
		}
	}

	got = orderStreamerTargets(targets, []int{13})
	want = []string{"short-rust", "long-rust", "short-fortnite", "other"}
	for i, name := range want {
		if got[i].Username != name {
			t.Fatalf("with priority: %v, want %v", usernamesOf(got), want)
		}
	}
}

func usernamesOf(targets []drops.StreamerTarget) []string {
	out := make([]string, len(targets))
	for i, target := range targets {
		out[i] = target.Username
	}
	return out
}

func TestOrderGeneralCategoriesShortestFirstHonorsPriority(t *testing.T) {
	remaining := map[int]int{5: 300, 13: 60, 42: 720, 99: 120}
	lookup := func(id int) int { return remaining[id] }

	got := orderGeneralCategories([]int{5, 13, 42, 99}, lookup, nil)
	want := []int{13, 99, 5, 42}
	if !slices.Equal(got, want) {
		t.Fatalf("without priority = %v, want %v", got, want)
	}

	got = orderGeneralCategories([]int{5, 13, 42, 99}, lookup, []int{42})
	want = []int{42, 13, 99, 5}
	if !slices.Equal(got, want) {
		t.Fatalf("with priority = %v, want %v", got, want)
	}
}

func TestBuildTreeShowsFeasibleTimesAndSkipsImpossible(t *testing.T) {
	now := time.Now()
	rewards := []RewardInfo{
		{ID: "r1", CampaignID: "rustmas", CampaignName: "Rustmas 2026", Name: "Reward A", RequiredUnits: 120, RemainingUnits: 120, CategoryID: 13, CategoryName: "Rust", Type: 2, EndsAt: now.Add(48 * time.Hour)},
		{ID: "r2", CampaignID: "rustmas", CampaignName: "Rustmas 2026", Name: "Reward B", RequiredUnits: 360, RemainingUnits: 360, CategoryID: 13, CategoryName: "Rust", Type: 2, EndsAt: now.Add(48 * time.Hour)},
		{ID: "r3", CampaignID: "rust-extra", CampaignName: "Rust Extra", Name: "Reward C", RequiredUnits: 180, RemainingUnits: 180, CategoryID: 13, CategoryName: "Rust", Type: 2, EndsAt: now.Add(48 * time.Hour)},
		{ID: "r4", CampaignID: "navi", CampaignName: "NaviGang Westcol", Name: "Navi Lambo", RequiredUnits: 1800, RemainingUnits: 1800, CategoryID: 261, CategoryName: "Special Events", Type: 1, EndsAt: now.Add(17 * time.Hour)},
		{ID: "r5", CampaignID: "fortnite", CampaignName: "Fortnite Drop", Name: "Claimed", RequiredUnits: 120, RemainingUnits: 0, Claimed: true, CategoryID: 3, CategoryName: "Fortnite", Type: 1, EndsAt: now.Add(20 * time.Hour)},
	}

	roots := BuildTreeFromRewards(rewards, map[int]string{13: "Rust", 261: "Special Events", 3: "Fortnite"})
	byName := make(map[string]*TreeNode)
	for _, root := range roots {
		byName[root.Label] = root
	}

	rust := byName["Rust"]
	if rust == nil || rust.Info != "6h" {
		t.Fatalf("Rust node = %+v, want Info 6h", rust)
	}
	if len(rust.Children) != 2 {
		t.Fatalf("Rust campaigns = %d, want 2", len(rust.Children))
	}
	for _, camp := range rust.Children {
		switch camp.Label {
		case "Rustmas 2026":
			if camp.Info != "6h" {
				t.Errorf("Rustmas Info = %q, want 6h", camp.Info)
			}
		case "Rust Extra":
			if camp.Info != "3h" {
				t.Errorf("Rust Extra Info = %q, want 3h", camp.Info)
			}
		}
	}

	special := byName["Special Events"]
	if special == nil || special.Info != "skipped" {
		t.Fatalf("Special Events node = %+v, want Info skipped", special)
	}
	if len(special.Children) != 1 || special.Children[0].Info != "30h, skipped" {
		t.Fatalf("NaviGang campaign = %+v, want Info %q", special.Children, "30h, skipped")
	}

	fortnite := byName["Fortnite"]
	if fortnite == nil || fortnite.Info != "done" {
		t.Fatalf("Fortnite node = %+v, want Info done", fortnite)
	}
	if len(fortnite.Children) != 1 || fortnite.Children[0].Info != "done" {
		t.Fatalf("Fortnite campaign = %+v, want Info done", fortnite.Children)
	}
}

func TestFormatWatchMinutes(t *testing.T) {
	tests := []struct {
		in   float64
		want string
	}{
		{0, "0m"},
		{45, "45m"},
		{60, "1h"},
		{90, "1h 30m"},
		{360, "6h"},
		{15000, "250h"},
	}
	for _, tt := range tests {
		if got := formatWatchMinutes(tt.in); got != tt.want {
			t.Errorf("formatWatchMinutes(%v) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestWrapLogContentWrapsLongLines(t *testing.T) {
	lines := []string{
		"short line",
		"[API] GET https://web.kick.com/api/v1/livestreams?limit=10&sort=viewer_count_desc&category_id=13",
	}
	wrapped := wrapLogContent(lines, 30)
	for _, line := range strings.Split(wrapped, "\n") {
		if len([]rune(line)) > 30 {
			t.Errorf("wrapped line is %d chars, want <= 30: %q", len([]rune(line)), line)
		}
	}
	// All original content must still be present (wrapping only, no clipping).
	compact := strings.Join(strings.Fields(wrapped), "")
	original := strings.Join(strings.Fields(strings.Join(lines, " ")), "")
	if compact != original {
		t.Errorf("wrapped content changed: got %q, want %q", compact, original)
	}
}

func TestCookieStoreReload(t *testing.T) {
	SetLogAdapter(make(chan string, 16))

	path := filepath.Join(t.TempDir(), "cookies.txt")
	write := func(token string) {
		t.Helper()
		line := "kick.com\tFALSE\t/\tTRUE\t0\tsession_token\t" + token + "\n"
		if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write("old")
	store := newCookieStore(map[string]string{"session_token": "old"})
	store.path = path

	changed, err := store.reload()
	if err != nil || changed {
		t.Fatalf("unchanged cookies: changed=%v err=%v, want false nil", changed, err)
	}

	write("new")
	changed, err = store.reload()
	if err != nil || !changed {
		t.Fatalf("new cookies: changed=%v err=%v, want true nil", changed, err)
	}
	if got := store.get()["session_token"]; got != "new" {
		t.Errorf("session_token = %q, want new", got)
	}

	// A bad cookies.txt must not throw away the session that is working.
	if err := os.WriteFile(path, []byte("# no cookies\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	changed, err = store.reload()
	if err == nil || changed {
		t.Fatalf("bad cookies: changed=%v err=%v, want false error", changed, err)
	}
	if got := store.get()["session_token"]; got != "new" {
		t.Errorf("session_token = %q, want new after failed reload", got)
	}
}

func TestActiveDropTargets(t *testing.T) {
	mgr := drops.NewManager(&kick.CampaignsResponse{Data: []kick.Campaign{
		{
			ID:       "general-campaign",
			Name:     "Rust General Drops",
			Category: kick.Category{ID: 13, Name: "Rust"},
			Rewards: []kick.Reward{
				{ID: "g1", Name: "Large Box", RequiredUnits: 120},
				{ID: "g2", Name: "Garage Door", RequiredUnits: 240},
			},
		},
		{
			ID:       "other-campaign",
			Name:     "Other General Drops",
			Category: kick.Category{ID: 99, Name: "Other"},
			Rewards: []kick.Reward{
				{ID: "g3", Name: "Badge", RequiredUnits: 30},
			},
		},
		{
			ID:       "streamer-campaign",
			Name:     "Team Spoonkid",
			Category: kick.Category{ID: 13, Name: "Rust"},
			Channels: []kick.Channel{{Slug: "spoonkid"}},
			Rewards: []kick.Reward{
				{ID: "s1", Name: "Pickaxe", RequiredUnits: 60},
			},
		},
	}})

	ids, label := activeDropTargets(mgr, true, 13, "random-streamer", "Rust")
	if !slices.Equal(ids, []string{"g1", "g2"}) {
		t.Errorf("general ids = %v, want [g1 g2]", ids)
	}
	if label != "Rust General Drops" {
		t.Errorf("general label = %q, want %q", label, "Rust General Drops")
	}

	ids, label = activeDropTargets(mgr, false, 13, "spoonkid", "")
	if !slices.Equal(ids, []string{"s1"}) {
		t.Errorf("streamer ids = %v, want [s1]", ids)
	}
	if label != "Pickaxe" {
		t.Errorf("streamer label = %q, want %q", label, "Pickaxe")
	}

	// A random general streamer must not highlight streamer-specific drops.
	ids, _ = activeDropTargets(mgr, true, 99, "spoonkid", "Other")
	if !slices.Equal(ids, []string{"g3"}) {
		t.Errorf("other-category ids = %v, want [g3]", ids)
	}
}
