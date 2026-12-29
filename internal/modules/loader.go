// Package modules registers and loads bot feature modules.
package modules

import (
	"fmt"
	"sort"
	"strings"

	"github.com/PaulSonOfLars/gotgbot/v2/ext"

	"github.com/ruizlenato/smudgelord/internal/modules/afk"
	"github.com/ruizlenato/smudgelord/internal/modules/config"
	"github.com/ruizlenato/smudgelord/internal/modules/lastfm"
	"github.com/ruizlenato/smudgelord/internal/modules/medias"
	"github.com/ruizlenato/smudgelord/internal/modules/menu"
	"github.com/ruizlenato/smudgelord/internal/modules/misc"
	"github.com/ruizlenato/smudgelord/internal/modules/referral"
	"github.com/ruizlenato/smudgelord/internal/modules/stickers"
	"github.com/ruizlenato/smudgelord/internal/modules/sudoers"
	"github.com/ruizlenato/smudgelord/internal/telegram/conversation"
)

func RegisterHandlers(dispatcher *ext.Dispatcher, manager *conversation.Manager) {
	packageLoaders := map[string]func(*ext.Dispatcher){
		"afk":      afk.Load,
		"config":   config.Load,
		"lastfm":   func(d *ext.Dispatcher) { lastfm.Load(d, manager) },
		"medias":   medias.Load,
		"menu":     func(d *ext.Dispatcher) { menu.Load(d, manager) },
		"misc":     misc.Load,
		"referral": referral.Load,
		"stickers": func(d *ext.Dispatcher) { stickers.Load(d, manager) },
		"sudoers":  sudoers.Load,
	}

	moduleNames := make([]string, 0, len(packageLoaders))
	for name := range packageLoaders {
		moduleNames = append(moduleNames, name)
	}
	sort.Strings(moduleNames)

	for _, name := range moduleNames {
		packageLoaders[name](dispatcher)
	}

	fmt.Printf("\033[0;35mModules Loaded:\033[0m %s\n", strings.Join(moduleNames, ", "))
}
