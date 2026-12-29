package medias

import (
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	mediaSendInterval     = 200 * time.Millisecond
	globalSendInterval    = 50 * time.Millisecond
	groupTokenCapacity    = 6.0
	groupTokenRefill      = 3 * time.Second
	chatLimiterTTL        = 15 * time.Minute
	chatLimiterSweepEvery = 5 * time.Minute
)

type globalRateLimiter struct {
	mu          sync.Mutex
	nextAllowed time.Time
}

var (
	globalLimiter       = &globalRateLimiter{}
	floodWaitRetryRegex = regexp.MustCompile(`retry after (\d+)`)
	sleepFunc           = time.Sleep
)

func waitForGlobalSlot() {
	globalLimiter.mu.Lock()
	now := time.Now()
	sendAt := now
	if globalLimiter.nextAllowed.After(sendAt) {
		sendAt = globalLimiter.nextAllowed
	}
	globalLimiter.nextAllowed = sendAt.Add(globalSendInterval)
	globalLimiter.mu.Unlock()

	if wait := sendAt.Sub(now); wait > 0 {
		time.Sleep(wait)
	}
}

func parseFloodWaitError(err error) (int, bool) {
	if err == nil {
		return 0, false
	}
	errMsg := err.Error()
	if !strings.Contains(strings.ToLower(errMsg), "too many requests") {
		return 0, false
	}
	matches := floodWaitRetryRegex.FindStringSubmatch(errMsg)
	if len(matches) < 2 {
		return 0, false
	}
	retryAfter, parseErr := strconv.Atoi(matches[1])
	if parseErr != nil {
		return 0, false
	}
	return retryAfter, true
}

type chatSendState struct {
	nextAllowed    time.Time
	floodWaitUntil time.Time
	tokens         float64
	lastRefill     time.Time
	lastActive     time.Time
}

var mediaSendLimiter = struct {
	mu    sync.Mutex
	chats map[int64]*chatSendState
}{
	chats: make(map[int64]*chatSendState),
}

var mediaSendLimiterJanitorOnce sync.Once

func getOrCreateChatSendStateLocked(chatID int64, now time.Time) *chatSendState {
	state, exists := mediaSendLimiter.chats[chatID]
	if !exists {
		state = &chatSendState{
			tokens:     groupTokenCapacity,
			lastRefill: now,
			lastActive: now,
		}
		mediaSendLimiter.chats[chatID] = state
	}
	return state
}

func handleFloodWait(chatID int64, retryAfter int) {
	now := time.Now()
	until := now.Add(time.Duration(retryAfter)*time.Second + 2*time.Second)

	mediaSendLimiter.mu.Lock()
	state := getOrCreateChatSendStateLocked(chatID, now)
	if until.After(state.floodWaitUntil) {
		state.floodWaitUntil = until
	}
	state.tokens = 1
	state.lastRefill = state.floodWaitUntil
	state.lastActive = now
	waitUntil := state.floodWaitUntil
	mediaSendLimiter.mu.Unlock()

	slog.Warn("Flood wait received, pausing chat limiter",
		"ChatID", chatID,
		"retry_after", retryAfter,
		"will_wait_until", waitUntil.Round(time.Second))
}

func reserveChatSendSlot(chatID int64, isGroup bool, cost int, now time.Time) (wait, floodWait time.Duration) {
	if cost < 1 {
		cost = 1
	}

	mediaSendLimiter.mu.Lock()
	defer mediaSendLimiter.mu.Unlock()

	state := getOrCreateChatSendStateLocked(chatID, now)
	state.lastActive = now

	sendAt := now
	if state.floodWaitUntil.After(now) {
		floodWait = state.floodWaitUntil.Sub(now)
		sendAt = state.floodWaitUntil
	}
	if state.nextAllowed.After(sendAt) {
		sendAt = state.nextAllowed
	}

	if isGroup {
		if sendAt.After(state.lastRefill) {
			elapsed := sendAt.Sub(state.lastRefill).Seconds()
			state.tokens = min(groupTokenCapacity, state.tokens+elapsed/groupTokenRefill.Seconds())
			state.lastRefill = sendAt
		}
		if state.tokens < 1.0 {
			deficit := 1.0 - state.tokens
			tokenWait := time.Duration(deficit * float64(groupTokenRefill))
			sendAt = sendAt.Add(tokenWait)
			state.tokens = 1.0
			state.lastRefill = sendAt
		}
		state.tokens -= float64(cost)
	}

	state.nextAllowed = sendAt.Add(mediaSendInterval)
	return sendAt.Sub(now), floodWait
}

func waitForMediaSendSlot(chatID int64, isGroup bool, cost int) {
	mediaSendLimiterJanitorOnce.Do(startMediaSendLimiterJanitor)

	wait, floodWait := reserveChatSendSlot(chatID, isGroup, cost, time.Now())
	if floodWait > 0 {
		slog.Info("Chat flood wait active, waiting", "ChatID", chatID, "duration", floodWait.Round(time.Second))
	}
	if wait > 0 {
		time.Sleep(wait)
	}
}

func startMediaSendLimiterJanitor() {
	go func() {
		ticker := time.NewTicker(chatLimiterSweepEvery)
		defer ticker.Stop()

		for range ticker.C {
			now := time.Now()
			cutoff := now.Add(-chatLimiterTTL)

			mediaSendLimiter.mu.Lock()
			for chatID, state := range mediaSendLimiter.chats {
				if state.lastActive.Before(cutoff) && !state.floodWaitUntil.After(now) {
					delete(mediaSendLimiter.chats, chatID)
				}
			}
			mediaSendLimiter.mu.Unlock()

			unavailableChats.mu.Lock()
			for chatID, until := range unavailableChats.until {
				if until.Before(now) {
					delete(unavailableChats.until, chatID)
				}
			}
			unavailableChats.mu.Unlock()

			chatMembership.mu.Lock()
			for chatID, verifiedAt := range chatMembership.verifiedAt {
				if verifiedAt.Before(now.Add(-chatMembershipTTL)) {
					delete(chatMembership.verifiedAt, chatID)
				}
			}
			chatMembership.mu.Unlock()
		}
	}()
}
