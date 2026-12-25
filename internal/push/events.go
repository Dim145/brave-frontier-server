package push

// Notifications for game events (§ 3.9 of the study): their texts, in English and in French
// (decision D6: the player's language when it is known, otherwise English), and the functions
// the hook points call. All of them return right away: reads and sends happen in a separate
// goroutine (Async), outside the caller's transaction.

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// bilingual returns a notification with English and French texts.
func bilingual(c Category, tag string, en, fr Text) Notification {
	return Notification{Category: c, Tag: tag, Texts: map[string]Text{"en": en, "fr": fr}}
}

// cut returns a free text (description of a gift, campaign title) cut to n characters.
func cut(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// GiftNotification is the notification for an admin gift in the player's box.
func GiftNotification(description string) Notification {
	d := cut(description, 120)
	en, fr := Text{Title: "A gift is waiting", Body: "A gift has arrived in your gift box."},
		Text{Title: "Un cadeau vous attend", Body: "Un cadeau est arrivé dans votre boîte."}
	if d != "" {
		en.Body = "A gift has arrived in your gift box: " + d
		fr.Body = "Un cadeau est arrivé dans votre boîte : " + d
	}
	return bilingual(Gift, TagGift, en, fr)
}

// CampaignNotification is the notification for a gift campaign delivered to the player; titleFR
// is the title for the players whose game is in French ("": title).
func CampaignNotification(id int64, title, titleFR string) Notification {
	t, tFR := cut(title, 80), cut(titleFR, 80)
	en, fr := Text{Title: "Gifts for everyone", Body: "New gifts are waiting in your gift box."},
		Text{Title: "Des cadeaux pour tous", Body: "De nouveaux cadeaux vous attendent dans votre boîte."}
	if t != "" {
		en.Title, fr.Title = t, t
	}
	if tFR != "" {
		fr.Title = tFR
	}
	return bilingual(Gift, TagCampaignPrefix+strconv.FormatInt(id, 10), en, fr)
}

// FriendRequestNotification is the notification for a friend request received from name.
func FriendRequestNotification(name string) Notification {
	name = cut(name, 40)
	return bilingual(Friend, TagFriendRequest,
		Text{Title: "Friend request", Body: name + " wants to be your friend."},
		Text{Title: "Demande d'ami", Body: name + " veut devenir votre ami."})
}

// FriendAcceptedNotification is the notification that name accepted the friend request.
func FriendAcceptedNotification(name string) Notification {
	name = cut(name, 40)
	return bilingual(Friend, TagFriendAccepted,
		Text{Title: "New friend", Body: name + " accepted your friend request."},
		Text{Title: "Nouvel ami", Body: name + " a accepté votre demande d'ami."})
}

// RaidCaptureNotification is the notification for an outpost (letter 1 to 5) taken by the guild
// (ours) or by the opponent.
func RaidCaptureNotification(ours bool, letter int, room int64) Notification {
	l := ""
	if letter >= 1 && letter <= 5 {
		l = " " + string(rune('A'+letter-1))
	}
	n := bilingual(Raid, TagRaidPrefix+strconv.FormatInt(room, 10),
		Text{Title: "Guild raid", Body: "The enemy guild took outpost" + l + "!"},
		Text{Title: "Raid de guilde", Body: "La guilde adverse a pris l'avant-poste" + l + " !"})
	if ours {
		n.Texts["en"] = Text{Title: "Guild raid", Body: "Your guild took outpost" + l + "."}
		n.Texts["fr"] = Text{Title: "Raid de guilde", Body: "Votre guilde a pris l'avant-poste" + l + "."}
	}
	n.Urgent = true
	return n
}

// RaidBossNotification is the notification for the opposing boss defeated by the guild.
func RaidBossNotification(room int64) Notification {
	n := bilingual(Raid, TagRaidPrefix+strconv.FormatInt(room, 10),
		Text{Title: "Guild raid", Body: "Your guild defeated the enemy boss!"},
		Text{Title: "Raid de guilde", Body: "Votre guilde a vaincu le boss adverse !"})
	n.Urgent = true
	return n
}

// RaidBattleNotification is the notification that the battle of a round begins.
func RaidBattleNotification(round int32) Notification {
	n := bilingual(Raid, TagRaidRound,
		Text{Title: "Guild raid", Body: fmt.Sprintf("Round %d: the battle has begun.", round)},
		Text{Title: "Raid de guilde", Body: fmt.Sprintf("Manche %d : le combat commence.", round)})
	n.Urgent = true
	return n
}

// RaidRewardsNotification is the notification that the rewards of a finished round can be
// claimed.
func RaidRewardsNotification(round int32) Notification {
	return bilingual(Raid, TagRaidRewards,
		Text{Title: "Guild raid", Body: fmt.Sprintf("Round %d is over: your rewards are waiting in the guild menu.", round)},
		Text{Title: "Raid de guilde", Body: fmt.Sprintf("La manche %d est finie : vos récompenses vous attendent dans le menu de la guilde.", round)})
}

// WeekNotification is the notification for the new game week, its featured event and its gates.
func WeekNotification(week int64, event string, gates []string) Notification {
	var en, fr []string
	if event = cut(event, 60); event != "" {
		en = append(en, "Featured event: "+event+".")
		fr = append(fr, "Événement vedette : "+event+".")
	}
	if len(gates) > 0 {
		g := cut(strings.Join(gates, ", "), 120)
		en = append(en, "Featured gates: "+g+".")
		fr = append(fr, "Portails vedettes : "+g+".")
	}
	if len(en) == 0 {
		en, fr = []string{"New events and gates await you."}, []string{"De nouveaux événements et portails vous attendent."}
	}
	return bilingual(Event, TagWeekPrefix+strconv.FormatInt(week, 10),
		Text{Title: "A new week begins", Body: strings.Join(en, " ")},
		Text{Title: "Une nouvelle semaine commence", Body: strings.Join(fr, " ")})
}

// ServerNotification is an admin announcement (restart, maintenance), free text.
func ServerNotification(title, body string) Notification {
	return Notification{Category: Server, Tag: TagServer, Title: cut(title, 80), Body: body}
}

// RestartNotification is the notification that the server restarts ("Restart" button of the
// admin).
func RestartNotification() Notification {
	return bilingual(Server, TagServer,
		Text{Title: "Server restart", Body: "The server is restarting. It will be back in a minute."},
		Text{Title: "Redémarrage du serveur", Body: "Le serveur redémarre. Il revient dans une minute."})
}

// ---------------------------------------------------------------------------------------
// Hook points.

// NotifyGift notifies a gift sent to a player (admin, MCP tool).
func NotifyGift(userID, description string) {
	Notify(context.Background(), []string{userID}, GiftNotification(description))
}

// NotifyCampaign notifies that campaign id is finished; all the players served are told, each in
// the language of their game (CampaignNotification).
func NotifyCampaign(id int64, title, titleFR string) {
	Async(func(ctx context.Context, s *Service) {
		res, err := s.db.Exec(ctx, "SELECT user_id FROM admin_gift_deliveries WHERE campaign_id=$1;", id)
		if err != nil {
			s.log.Warn("push: players of a campaign", "campaign", id, "error", err.Error())
			return
		}
		ids := make([]string, 0, res.Len())
		for _, row := range res.Rows() {
			ids = append(ids, row.String("user_id"))
		}
		s.Notify(ctx, ids, CampaignNotification(id, title, titleFR))
	})
}

// playerName returns a player's display name, "A Summoner" if it is missing.
func (s *Service) playerName(ctx context.Context, userID string) string {
	res, err := s.db.Exec(ctx, "SELECT username FROM user_info WHERE id=$1;", userID)
	if err != nil || res.Empty() || res.At(0).String("username") == "" {
		return "A Summoner"
	}
	return res.At(0).String("username")
}

// NotifyFriendRequest notifies that from sent to a friend request.
func NotifyFriendRequest(from, to string) {
	Async(func(ctx context.Context, s *Service) {
		s.Notify(ctx, []string{to}, FriendRequestNotification(s.playerName(ctx, from)))
	})
}

// NotifyFriendAccepted notifies that accepter accepted applicant's request.
func NotifyFriendAccepted(accepter, applicant string) {
	Async(func(ctx context.Context, s *Service) {
		s.Notify(ctx, []string{applicant}, FriendAcceptedNotification(s.playerName(ctx, accepter)))
	})
}

// NotifyGuild sends a notification to the guild members, except those in except (present on
// the real-time channel).
func NotifyGuild(guildID int32, except map[string]bool, n Notification) {
	Async(func(ctx context.Context, s *Service) {
		s.NotifyGuild(ctx, guildID, except, n)
	})
}

// NotifyGuild runs Service.Notify for the guild members, except those in except.
func (s *Service) NotifyGuild(ctx context.Context, guildID int32, except map[string]bool, n Notification) Report {
	res, err := s.db.Exec(ctx, "SELECT member_id AS user_id FROM user_guild_members WHERE guild_id=$1;", guildID)
	if err != nil {
		s.log.Warn("push: members of a guild", "guild", guildID, "error", err.Error())
		return Report{}
	}
	var ids []string
	for _, row := range res.Rows() {
		if id := row.String("user_id"); !except[id] {
			ids = append(ids, id)
		}
	}
	return s.Notify(ctx, ids, n)
}
