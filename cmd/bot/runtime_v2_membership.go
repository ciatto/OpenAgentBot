package main

import "strings"

func activeRuntimeV2Bot(all []Bot, id string) (Bot, error) {
	var bot Bot
	for _, b := range all {
		if b.ID == id {
			bot = b
		}
	}
	if bot.ID == "" || bot.Status != "active" {
		return Bot{}, errInvalid
	}

	return bot, nil
}

func runtimeV2ChannelAllowsBot(channel, botID string, members []Bot) bool {
	if strings.HasPrefix(channel, "group_") {
		member := false
		for _, b := range members {
			if b.ID == botID {
				member = true
				break
			}
		}
		if !member {
			return false
		}
	}

	return true
}
