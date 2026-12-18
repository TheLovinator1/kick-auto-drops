package tui

import (
	"context"
	"fmt"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"kickautodrops/internal/cookies"
	"kickautodrops/internal/drops"
	"kickautodrops/internal/kick"
	"kickautodrops/internal/log"
	"kickautodrops/internal/viewer"
)

// programRef holds a reference to the running bubbletea program,
// set by RunFarming so the farming loop can send messages to the TUI.
var programRef *tea.Program

const (
	// refreshInterval controls how often a long-running session checks for new
	// campaigns, re-reads cookies.txt and syncs progress from Kick.
	refreshInterval = 2 * time.Minute
	cookieFile      = "cookies.txt"
)

// cookieStore holds the cookies currently in use. A long-running session can
// pick up a refreshed cookies.txt without restarting.
type cookieStore struct {
	mu     sync.RWMutex
	path   string
	values map[string]string
}

func newCookieStore(values map[string]string) *cookieStore {
	return &cookieStore{path: cookieFile, values: values}
}

func (s *cookieStore) get() map[string]string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.values
}

// reload reads cookies.txt and swaps the cookies in when session_token has
// changed. It reports whether new cookies were loaded.
func (s *cookieStore) reload() (bool, error) {
	values, err := cookies.Load(s.path)
	if err != nil {
		return false, err
	}
	if values["session_token"] == "" {
		return false, fmt.Errorf("no session_token in %s", s.path)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if values["session_token"] == s.values["session_token"] {
		return false, nil
	}
	s.values = values
	return true, nil
}

// ParsePriority parses the -priority flag: a comma-separated list of game
// category IDs. Duplicates keep their first position; empty entries are
// ignored.
func ParsePriority(s string) ([]int, error) {
	var ids []int
	seen := make(map[int]bool)

	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := strconv.Atoi(part)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("%q is not a positive category ID", part)
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}

	return ids, nil
}

func priorityRank(priority []int) map[int]int {
	rank := make(map[int]int, len(priority))
	for i, id := range priority {
		if _, exists := rank[id]; !exists {
			rank[id] = i
		}
	}
	return rank
}

// rankOf gives unlisted categories a rank after every listed one so they keep
// their original relative order at the end.
func rankOf(rank map[int]int, id int) int {
	if r, ok := rank[id]; ok {
		return r
	}
	return len(rank)
}

// prioritizeCategories orders categories by the priority list without
// removing any of them.
func prioritizeCategories(categories, priority []int) []int {
	if len(priority) == 0 {
		return categories
	}
	rank := priorityRank(priority)
	out := append([]int(nil), categories...)
	sort.SliceStable(out, func(i, j int) bool {
		return rankOf(rank, out[i]) < rankOf(rank, out[j])
	})
	return out
}

// prioritizeStreamerTargets orders streamer targets by their campaign's
// category priority, leaving unprioritized targets in their original order.
func prioritizeStreamerTargets(targets []drops.StreamerTarget, priority []int) []drops.StreamerTarget {
	if len(priority) == 0 {
		return targets
	}
	rank := priorityRank(priority)
	out := append([]drops.StreamerTarget(nil), targets...)
	sort.SliceStable(out, func(i, j int) bool {
		return rankOf(rank, out[i].CategoryID) < rankOf(rank, out[j].CategoryID)
	})
	return out
}

// orderStreamerTargets watches shorter drops first so a single long drop
// cannot block quicker ones. Category priority still takes precedence.
func orderStreamerTargets(targets []drops.StreamerTarget, priority []int) []drops.StreamerTarget {
	out := append([]drops.StreamerTarget(nil), targets...)
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].RequiredSeconds < out[j].RequiredSeconds
	})
	return prioritizeStreamerTargets(out, priority)
}

// orderGeneralCategories farms categories with the least remaining watch
// time first, while still honoring -priority. Categories whose drops cannot
// finish before their campaign ends are already excluded by the manager.
func orderGeneralCategories(categories []int, remaining func(int) int, priority []int) []int {
	out := append([]int(nil), categories...)
	remainingByCategory := make(map[int]int, len(out))
	for _, id := range out {
		remainingByCategory[id] = remaining(id)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return remainingByCategory[out[i]] < remainingByCategory[out[j]]
	})
	return prioritizeCategories(out, priority)
}

// FarmingMode represents the type of drop farming to do.
type FarmingMode int

const (
	ModeStreamer FarmingMode = iota // watch specific streamers from campaigns
	ModeGeneral                     // watch random category streamers
)

// RunFarming starts the farming loop in a background goroutine.
// It stores the program reference for sending tree updates to the TUI.
func RunFarming(
	ctx context.Context,
	client *kick.Client,
	logCh chan string,
	program *tea.Program,
	mode FarmingMode,
	categoryID int,
	priority []int,
) {
	programRef = program
	go func() {
		if err := farmingLoop(ctx, client, logCh, mode, categoryID, priority); err != nil {
			select {
			case logCh <- fmt.Sprintf("❌ Fatal error: %v", err):
			default:
			}
			select {
			case logCh <- ContactLine:
			default:
			}
		}
	}()
}

// farmingLoop is the main orchestration loop.
func farmingLoop(
	ctx context.Context,
	client *kick.Client,
	logCh chan string,
	mode FarmingMode,
	categoryID int,
	priority []int,
) error {

	logCh <- "🚀 KickAutoDrops starting..."
	logCh <- ""
	logCh <- ContactLine
	logCh <- ""
	sendStatusUpdate("", "Starting...")

	// ---- Step 1: Load cookies ----
	logCh <- "📋 Loading cookies..."
	cookieMap, err := cookies.Load("cookies.txt")
	if err != nil {
		logCh <- ""
		logCh <- "❌ cookies.txt not found!"
		logCh <- ""
		logCh <- "📌 How to set up cookies.txt:"
		logCh <- ""
		logCh <- "  1. Install a cookie export extension:"
		logCh <- "     Chrome:  https://chromewebstore.google.com/detail/get-cookiestxt-locally/cclelndahbckbenkjhflpdbgdldlbecc"
		logCh <- "     Firefox: https://addons.mozilla.org/en-US/firefox/addon/get-cookies-txt-locally/"
		logCh <- ""
		logCh <- "  2. Go to https://kick.com and log in"
		logCh <- "  3. Click the extension → Export all cookies"
		logCh <- "  4. Place the exported cookies.txt next to the executable"
		wd, _ := os.Getwd()
		logCh <- fmt.Sprintf("     Expected path: %s/cookies.txt", wd)
		logCh <- ContactLine
		return fmt.Errorf("cookies.txt not found")
	}
	logCh <- fmt.Sprintf("📋 ✓ Loaded %d cookies", len(cookieMap))
	store := newCookieStore(cookieMap)

	// ---- Step 2: Fetch campaigns (retry instead of dying on a hiccup) ----
	logCh <- ""
	logCh <- "📡 Fetching drop campaigns..."
	var campaigns *kick.CampaignsResponse
	for {
		campaigns, err = client.GetAllCampaigns()
		if err == nil {
			break
		}
		logCh <- fmt.Sprintf("⚠ Could not fetch campaigns (%v), retrying in 30s...", err)
		if !sleepOrDone(ctx, 30*time.Second) {
			return ctx.Err()
		}
	}
	logCh <- fmt.Sprintf("📡 ✓ Got %d campaigns", len(campaigns.Data))
	if len(priority) > 0 {
		logCh <- fmt.Sprintf("🎯 Priority games: %v", priority)
	}

	// ---- Step 3: Create manager ----
	mgr := drops.NewManager(campaigns)

	// ---- Step 4: Sync/claim initial state (using cached cookies) ----
	logCh <- ""
	logCh <- "🔄 Checking claim status..."
	if err := syncWithCookies(client, mgr, store.get()); err != nil {
		logCh <- fmt.Sprintf("⚠ Sync warning: %v", err)
	} else {
		logCh <- "🔄 ✓ Claim check complete"
	}

	// ---- Step 5: Build and send initial tree ----
	sendRemainingTime(mgr)
	sendTreeUpdate(logCh, buildTreeFromManager(mgr))

	// ---- Step 6: Keep progress, campaigns and cookies fresh ----
	go refreshLoop(ctx, client, mgr, store, logCh, campaigns)

	// ---- Step 7: Run the farming loop based on mode ----
	switch mode {
	case ModeStreamer:
		return runStreamerMode(ctx, client, mgr, logCh, store, categoryID, priority)
	case ModeGeneral:
		return runGeneralMode(ctx, client, mgr, logCh, store, categoryID, priority, nil)
	default:
		return runGeneralMode(ctx, client, mgr, logCh, store, categoryID, priority, nil)
	}
}

// refreshLoop keeps a long-running session up to date: it re-reads cookies,
// refetches campaigns and syncs progress every two minutes. Campaigns that go
// live later are added to the manager and picked up by the farming loops.
func refreshLoop(
	ctx context.Context,
	client *kick.Client,
	mgr *drops.Manager,
	store *cookieStore,
	logCh chan<- string,
	initial *kick.CampaignsResponse,
) {
	knownCampaigns := make(map[string]bool, len(initial.Data))
	for _, c := range initial.Data {
		knownCampaigns[c.ID] = true
	}

	ticker := time.NewTicker(refreshInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			reloaded, err := store.reload()
			switch {
			case err != nil:
				logCh <- fmt.Sprintf("⚠ Could not reload cookies.txt: %v", err)
			case reloaded:
				logCh <- "🍪 Cookies reloaded from disk"
			}

			fresh, err := client.GetAllCampaigns()
			if err != nil {
				logCh <- fmt.Sprintf("⚠ Could not refresh campaigns (%v), retrying next check...", err)
			} else {
				var newNames []string
				for _, c := range fresh.Data {
					if c.Status == "expired" || knownCampaigns[c.ID] {
						continue
					}
					knownCampaigns[c.ID] = true
					newNames = append(newNames, c.Name)
				}

				added, removed := mgr.UpdateFromCampaigns(fresh)
				if len(newNames) > 0 {
					logCh <- fmt.Sprintf("🆕 New campaign(s): %s", strings.Join(newNames, ", "))
				}
				if added > 0 || removed > 0 {
					logCh <- fmt.Sprintf("📡 Campaigns refreshed: +%d rewards, -%d ended", added, removed)
				}
			}

			syncAndRedraw(client, mgr, store, logCh)
		}
	}
}

// syncAndRedraw fetches server progress (and claims completed rewards), then
// refreshes the timer and the drop tree.
func syncAndRedraw(client *kick.Client, mgr *drops.Manager, store *cookieStore, logCh chan<- string) {
	if err := syncWithCookies(client, mgr, store.get()); err != nil {
		logCh <- fmt.Sprintf("⚠ Sync warning: %v", err)
		return
	}
	sendRemainingTime(mgr)
	sendTreeUpdate(logCh, buildTreeFromManager(mgr))
}

// runStreamerMode watches specific streamers from campaigns.
func runStreamerMode(
	ctx context.Context,
	client *kick.Client,
	mgr *drops.Manager,
	logCh chan string,
	store *cookieStore,
	categoryID int,
	priority []int,
) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		targets := orderStreamerTargets(mgr.CollectUsernames(), priority)
		if len(targets) == 0 {
			logCh <- "✅ No streamer drops available, farming general drops until new campaigns appear..."
			err := runGeneralMode(ctx, client, mgr, logCh, store, categoryID, priority, func() bool {
				return len(mgr.CollectUsernames()) > 0
			})
			if err != nil {
				return err
			}
			continue
		}

		for _, target := range targets {
			if target.Claimed {
				continue
			}

			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}

			logCh <- ""
			logCh <- fmt.Sprintf("🔍 Checking %s...", target.Username)
			sendStatusUpdate("", fmt.Sprintf("🔍 Checking %s...", target.Username))
			// Check if online and playing the right game
			info, err := client.GetStreamInfo(target.Username)
			if err != nil {
				logCh <- fmt.Sprintf("⚠ Error checking %s: %v", target.Username, err)
				continue
			}

			if !info.IsLive {
				logCh <- fmt.Sprintf("✗ %s is offline", target.Username)
				sendStatusUpdate("", fmt.Sprintf("✗ %s offline", target.Username))
				continue
			}

			// Use the category from the campaign that owns this reward. A
			// CLI -category value, when set, takes precedence as a filter.
			targetCategory := target.CategoryID
			if categoryID != 0 {
				if targetCategory != 0 && targetCategory != categoryID {
					logCh <- fmt.Sprintf("⏭ Skipping %s (category %d ≠ %d)", target.Username, targetCategory, categoryID)
					continue
				}
				targetCategory = categoryID
			}
			if targetCategory != 0 && info.GameID() != 0 && info.GameID() != targetCategory {
				logCh <- fmt.Sprintf("✗ %s is playing another game (category %d)", target.Username, info.GameID())
				sendStatusUpdate("", fmt.Sprintf("✗ %s wrong game", target.Username))
				continue
			}

			// Watch this streamer
			remaining := target.RequiredSeconds
			watchDuration := time.Duration(remaining+120) * time.Second // +2 min buffer
			logCh <- fmt.Sprintf("⏱ Watching %s for %v...", target.Username, watchDuration)
			sendStatusUpdate(target.Username, "Watching...")
			sendActiveDrop(mgr, false, targetCategory, target.Username, "")

			// Rebuild tree with watching status
			sendTreeUpdate(logCh, buildTreeFromManager(mgr))

			earlyEnd, err := viewer.RunWithTimer(ctx, client, mgr, target.Username, targetCategory, false, watchDuration, store.get())
			if err != nil {
				logCh <- fmt.Sprintf("❌ Error watching %s: %v", target.Username, err)
				sendStatusUpdate("", "Error")
				clearActiveDrop()
				if !sleepOrDone(ctx, 10*time.Second) {
					return ctx.Err()
				}
				continue
			}

			if earlyEnd {
				logCh <- fmt.Sprintf("⚠ %s stream ended early, finding next...", target.Username)
				sendStatusUpdate("", "Stream ended early")
				clearActiveDrop()
				if !sleepOrDone(ctx, 5*time.Second) {
					return ctx.Err()
				}
				break // re-collect usernames
			}

			logCh <- fmt.Sprintf("✅ Finished watching %s", target.Username)
			sendStatusUpdate("", "Done, syncing...")
			clearActiveDrop()

			// Sync progress (no disk I/O, uses cached cookies)
			if err := syncWithCookies(client, mgr, store.get()); err != nil {
				logCh <- fmt.Sprintf("⚠ Sync warning: %v", err)
			}
			sendRemainingTime(mgr)

			// Rebuild tree
			sendTreeUpdate(logCh, buildTreeFromManager(mgr))
		}

		// Wait before checking again
		logCh <- "⏳ Waiting 30s before next check..."
		sendStatusUpdate("", "Waiting 30s...")
		if !sleepOrDone(ctx, 30*time.Second) {
			return ctx.Err()
		}
	}
}

// runGeneralMode watches random streamers in every category that still has
// unclaimed category-wide (type 2) rewards. The category comes from the
// campaign itself; -category is only an optional filter (0 = all categories).
// If shouldStop is set, the loop returns when streamer work becomes available
// again so a new streamer campaign can take over from the general fallback.
func runGeneralMode(
	ctx context.Context,
	client *kick.Client,
	mgr *drops.Manager,
	logCh chan string,
	store *cookieStore,
	categoryID int,
	priority []int,
	shouldStop func() bool,
) error {
	for {
		if shouldStop != nil && shouldStop() {
			return nil
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		categories := mgr.GeneralCategories()
		if categoryID != 0 {
			var filtered []int
			for _, id := range categories {
				if id == categoryID {
					filtered = append(filtered, id)
				}
			}
			categories = filtered
		}
		categories = orderGeneralCategories(categories, mgr.GeneralRemainingSeconds, priority)

		if len(categories) == 0 {
			if categoryID != 0 {
				logCh <- fmt.Sprintf("⏳ No active category-wide drops in category %d, checking again...", categoryID)
			} else {
				logCh <- "⏳ No active category-wide drops, checking again..."
			}
			sendStatusUpdate("", "Waiting for general drops")
			clearActiveDrop()
			if !sleepOrDone(ctx, 60*time.Second) {
				return ctx.Err()
			}
			continue
		}

		for _, category := range categories {
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}
			if shouldStop != nil && shouldStop() {
				return nil
			}

			// One watched stream advances every general reward in the
			// category, so wait for the reward that needs the most time.
			remaining := mgr.GeneralRemainingSeconds(category)
			if remaining <= 0 {
				continue
			}

			categoryName := categoryNameFor(mgr, category)

			stream, err := client.GetRandomStreamFromCategory(category, 10)
			if err != nil {
				logCh <- fmt.Sprintf("⚠ No streams found in %s, retrying...", categoryName)
				continue
			}

			username := stream.Channel.Slug
			if username == "" {
				username = stream.Channel.Username
			}
			logCh <- fmt.Sprintf("🎲 Selected random streamer in %s: %s", categoryName, username)

			watchDuration := time.Duration(remaining+120) * time.Second
			logCh <- fmt.Sprintf("⏱ Watching %s for %v (general drops in %s)...", username, watchDuration, categoryName)
			sendStatusUpdate(username, "Watching general drops...")
			sendActiveDrop(mgr, true, category, username, categoryName)
			sendTreeUpdate(logCh, buildTreeFromManager(mgr))

			earlyEnd, err := viewer.RunWithTimer(ctx, client, mgr, username, category, true, watchDuration, store.get())
			if err != nil {
				logCh <- fmt.Sprintf("❌ Error watching %s: %v", username, err)
				sendStatusUpdate("", "Error")
				clearActiveDrop()
				if !sleepOrDone(ctx, 10*time.Second) {
					return ctx.Err()
				}
				continue
			}

			if earlyEnd {
				logCh <- fmt.Sprintf("⚠ %s stream ended early", username)
				sendStatusUpdate("", "Stream ended early")
				clearActiveDrop()
				if !sleepOrDone(ctx, 5*time.Second) {
					return ctx.Err()
				}
				continue
			}

			logCh <- fmt.Sprintf("✅ Finished watching %s", username)
			sendStatusUpdate("", "Syncing...")
			clearActiveDrop()

			if err := syncWithCookies(client, mgr, store.get()); err != nil {
				logCh <- fmt.Sprintf("⚠ Sync warning: %v", err)
			}
			sendRemainingTime(mgr)
			sendTreeUpdate(logCh, buildTreeFromManager(mgr))
		}

		if !sleepOrDone(ctx, 5*time.Second) {
			return ctx.Err()
		}
	}
}

// sleepOrDone waits for d, unless the context is cancelled first. It reports
// whether the full delay elapsed.
func sleepOrDone(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// categoryNameFor returns the campaign category name for a category ID. It
// reads from the manager so newly refreshed campaigns get a proper name too.
func categoryNameFor(mgr *drops.Manager, categoryID int) string {
	for _, r := range mgr.GetRewards() {
		if r.CategoryID == categoryID && r.CategoryName != "" {
			return r.CategoryName
		}
	}
	return fmt.Sprintf("category %d", categoryID)
}

// sendTreeUpdate sends a tree update to the TUI via the program reference.
func sendTreeUpdate(_ chan<- string, nodes []*TreeNode) {
	if programRef != nil {
		programRef.Send(TreeUpdateMsg{Nodes: nodes})
	}
}

// sendStatusUpdate sends a status bar update to the TUI.
func sendStatusUpdate(streamer, status string) {
	if programRef != nil {
		programRef.Send(StatusUpdateMsg{Streamer: streamer, Status: status})
	}
}

// sendActiveDrop tells the TUI which rewards the current watch session is
// farming, so the footer and the drop tree can highlight them.
func sendActiveDrop(mgr *drops.Manager, general bool, categoryID int, username, categoryName string) {
	ids, label := activeDropTargets(mgr, general, categoryID, username, categoryName)
	if programRef != nil {
		programRef.Send(ActiveDropMsg{RewardIDs: ids, Label: label})
	}
}

// clearActiveDrop removes the active highlight from the UI.
func clearActiveDrop() {
	if programRef != nil {
		programRef.Send(ActiveDropMsg{})
	}
}

// activeDropTargets returns the unclaimed rewards a session will advance.
// General sessions advance every category-wide reward in the category;
// streamer sessions advance only rewards that list the watched streamer.
func activeDropTargets(mgr *drops.Manager, general bool, categoryID int, username, categoryName string) ([]string, string) {
	var ids []string
	var labels []string
	seen := make(map[string]bool)

	for _, r := range mgr.GetRewards() {
		if r.Claimed {
			continue
		}

		var label string
		if general {
			if r.Type != 2 || (categoryID != 0 && r.CategoryID != categoryID) {
				continue
			}
			label = r.CampaignName
			if label == "" {
				label = r.Name
			}
		} else {
			if r.Type != 1 || !slices.Contains(r.Usernames, username) {
				continue
			}
			label = r.Name
		}

		ids = append(ids, r.ID)
		if label != "" && !seen[label] {
			seen[label] = true
			labels = append(labels, label)
		}
	}

	if len(labels) == 0 {
		switch {
		case general && categoryName != "":
			labels = append(labels, categoryName+" general drops")
		case username != "":
			labels = append(labels, username)
		default:
			labels = append(labels, "Current drop")
		}
	}

	return ids, strings.Join(labels, ", ")
}

// sendRemainingTime calculates and sends the total remaining watch time.
func sendRemainingTime(mgr *drops.Manager) {
	if programRef != nil {
		programRef.Send(RemainingTimeMsg{Seconds: mgr.TotalRemainingSeconds()})
	}
}

// syncWithCookies fetches drop progress from the server and syncs the manager,
// using already-loaded cookies (no disk I/O, no duplicate cookie parsing).
func syncWithCookies(client *kick.Client, mgr *drops.Manager, cookies map[string]string) error {
	progress, err := client.GetDropsProgress(cookies)
	if err != nil {
		return fmt.Errorf("get drops progress: %w", err)
	}
	return mgr.SyncFromServer(progress, client, cookies)
}

// buildTreeFromManager builds the tree structure from the manager's live state.
func buildTreeFromManager(mgr *drops.Manager) []*TreeNode {
	rewards := mgr.GetRewards()
	if len(rewards) == 0 {
		return nil
	}

	// Build category name map from the rewards themselves
	catNames := make(map[int]string)
	for _, r := range rewards {
		if r.CategoryName != "" {
			catNames[r.CategoryID] = r.CategoryName
		}
	}

	var allRewards []RewardInfo
	for _, r := range rewards {
		catName := catNames[r.CategoryID]
		if catName == "" {
			catName = fmt.Sprintf("Category %d", r.CategoryID)
		}

		ri := RewardInfo{
			ID:             r.ID,
			CampaignID:     r.CampaignID,
			CampaignName:   r.CampaignName,
			Name:           r.Name,
			RequiredUnits:  r.RequiredUnits,
			RemainingUnits: r.RemainingUnits,
			Claimed:        r.Claimed,
			CategoryID:     r.CategoryID,
			CategoryName:   catName,
			Type:           r.Type,
			EndsAt:         r.EndsAt,
		}
		allRewards = append(allRewards, ri)
	}

	return BuildTreeFromRewards(allRewards, catNames)
}

// SetLogAdapter initializes the log adapter to send output to the given channel.
func SetLogAdapter(logCh chan string) {
	log.SetLogger(func(format string, args ...any) {
		line := fmt.Sprintf(format, args...)
		// Strip trailing newline if present (log.Println adds one)
		line = strings.TrimSuffix(line, "\n")
		select {
		case logCh <- line:
		default:
			// Drop log line if channel buffer is full
		}
	})
}
