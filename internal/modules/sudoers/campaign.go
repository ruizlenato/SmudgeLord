package sudoers

import (
	"crypto/rand"
	"sync"
)

type announcement struct {
	id            string
	chatID        int64
	content       announceContent
	lang          string
	broadcastType string
}

var campaigns struct {
	sync.Mutex
	pending announcement
}

func beginAnnouncement(chatID int64, content announceContent) string {
	campaigns.Lock()
	defer campaigns.Unlock()
	campaigns.pending = announcement{id: rand.Text(), chatID: chatID, content: content}
	return campaigns.pending.id
}

func advanceAnnouncement(chatID int64, id, action, value string) (announcement, bool) {
	campaigns.Lock()
	defer campaigns.Unlock()
	c := campaigns.pending
	if id == "" || id != c.id || chatID != c.chatID || value == "" {
		return announcement{}, false
	}
	switch action {
	case "lang":
		if c.lang != "" {
			return announcement{}, false
		}
		campaigns.pending.lang = value
	case "type":
		if c.lang == "" || c.broadcastType != "" || (value != "users" && value != "groups" && value != "all") {
			return announcement{}, false
		}
		campaigns.pending.broadcastType = value
	case "confirm":
		if c.lang == "" || c.broadcastType == "" || (value != "yes" && value != "no") {
			return announcement{}, false
		}
		campaigns.pending = announcement{}
		return c, true
	default:
		return announcement{}, false
	}
	return campaigns.pending, true
}
