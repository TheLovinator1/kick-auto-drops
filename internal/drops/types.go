package drops

import (
	"sync"
	"time"

	"kickautodrops/internal/kick"
)

// TrackedReward holds the state of a single reward during a session.
//   - Type 1: streamer-specific (has Usernames)
//   - Type 2: general category (no Usernames)
type TrackedReward struct {
	ID             string
	CampaignID     string
	CampaignName   string
	Name           string
	RequiredUnits  float64 // total minutes needed (from campaigns API)
	RemainingUnits float64 // minutes left to watch (counted down locally)
	Claimed        bool
	Type           int // 1 = streamer, 2 = general
	Usernames      []string
	CategoryID     int
	CategoryName   string
	EndsAt         time.Time // campaign end; zero when the API did not provide one
}

// StreamerTarget returned by CollectUsernames for the farming loop.
type StreamerTarget struct {
	Username        string
	RequiredSeconds int
	Claimed         bool
	CategoryID      int // category of the campaign the target belongs to
}

// Manager holds in-memory state of all tracked rewards. It is safe for
// concurrent use by the farming loop, WebSocket progress writers and the
// background refresh goroutine.
type Manager struct {
	mu      sync.RWMutex
	rewards []TrackedReward
}

// NewManager creates a Manager from the campaigns API response.
func NewManager(campaigns *kick.CampaignsResponse) *Manager {
	return &Manager{rewards: rewardsFromCampaigns(campaigns)}
}

// rewardsFromCampaigns builds the initial state for every reward in active
// campaigns. Expired campaigns and campaigns without a category are ignored.
func rewardsFromCampaigns(campaigns *kick.CampaignsResponse) []TrackedReward {
	var rewards []TrackedReward

	for _, campaign := range campaigns.Data {
		if campaign.Status == "expired" || campaign.Category.ID == 0 {
			continue
		}

		channels := campaign.Channels
		hasChannels := len(channels) > 0

		usernames := make([]string, 0, len(channels))
		for _, ch := range channels {
			if ch.Slug != "" {
				usernames = append(usernames, ch.Slug)
			}
		}

		for _, reward := range campaign.Rewards {
			r := TrackedReward{
				ID:             reward.ID,
				CampaignID:     campaign.ID,
				CampaignName:   campaign.Name,
				Name:           reward.Name,
				RequiredUnits:  reward.RequiredUnits,
				RemainingUnits: reward.RequiredUnits,
				Type:           2,
				CategoryID:     campaign.Category.ID,
				CategoryName:   campaign.Category.Name,
				EndsAt:         campaign.EndsAt,
			}

			if hasChannels {
				r.Type = 1
				r.Usernames = usernames
			}

			rewards = append(rewards, r)
		}
	}

	return rewards
}
