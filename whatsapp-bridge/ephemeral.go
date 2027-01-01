package main

import (
	"context"
	"time"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Disappearing messages ("mensagens temporárias"): each message must carry the chat's timer, otherwise the phones show
// "Esta mensagem não desaparecerá. A pessoa pode estar usando uma versão mais antiga do WhatsApp" and keep it forever.
// Groups: the timer comes from the group info. Direct chats have no such query, so it is learned from the messages
// (every message of a chat with the timer on carries it), from the setting change and from history syncs.

type chatTimer struct {
	seconds   uint32
	settingTS int64 // when the setting was changed (unix seconds), 0 = unknown
}

func createEphemeralTable(store *MessageStore) error {
	_, err := store.db.Exec(`CREATE TABLE IF NOT EXISTS chat_ephemeral (chat_jid TEXT PRIMARY KEY, seconds INTEGER,
		setting_ts INTEGER, seen_at INTEGER)`)
	return err
}

// saveTimer keeps the newest information about the chat; seenAt is when it was true (old messages never win).
func saveTimer(store *MessageStore, chatJID string, t chatTimer, seenAt time.Time) error {
	_, err := store.db.Exec(
		`INSERT INTO chat_ephemeral (chat_jid, seconds, setting_ts, seen_at) VALUES (?, ?, ?, ?)
		 ON CONFLICT(chat_jid) DO UPDATE SET
		   setting_ts = CASE WHEN excluded.setting_ts = 0 AND excluded.seconds = chat_ephemeral.seconds
		                     THEN chat_ephemeral.setting_ts ELSE excluded.setting_ts END,
		   seconds = excluded.seconds, seen_at = excluded.seen_at
		 WHERE excluded.seen_at >= chat_ephemeral.seen_at`,
		chatJID, t.seconds, t.settingTS, seenAt.Unix())
	return err
}

func storedTimer(store *MessageStore, chatJID string) chatTimer {
	var t chatTimer
	if store != nil {
		store.db.QueryRow(`SELECT seconds, setting_ts FROM chat_ephemeral WHERE chat_jid = ?`, chatJID).Scan(&t.seconds, &t.settingTS)
	}
	return t
}

// timerFromMessage reads the timer a message carries. ok=false: the message says nothing about it (which is not proof
// that the timer is off: some clients, like older versions of this bridge, do not send it).
func timerFromMessage(msg *waProto.Message) (chatTimer, bool) {
	if pm := msg.GetProtocolMessage(); pm != nil {
		if pm.GetType() == waProto.ProtocolMessage_EPHEMERAL_SETTING {
			return chatTimer{pm.GetEphemeralExpiration(), pm.GetEphemeralSettingTimestamp()}, true
		}
		return chatTimer{}, false
	}
	var t chatTimer
	eachContent(msg, func(content protoreflect.Message, field protoreflect.FieldDescriptor) {
		if content.Has(field) {
			if ctx, ok := content.Get(field).Message().Interface().(*waProto.ContextInfo); ok && ctx.GetExpiration() > 0 {
				t = chatTimer{ctx.GetExpiration(), ctx.GetEphemeralSettingTimestamp()}
			}
		}
	})
	return t, t.seconds > 0
}

func learnTimer(store *MessageStore, chat types.JID, msg *waProto.Message, seenAt time.Time) {
	switch chat.Server {
	case types.GroupServer, types.DefaultUserServer, types.HiddenUserServer:
		if t, ok := timerFromMessage(msg); ok {
			saveTimer(store, chat.String(), t, seenAt)
		}
	}
}

// eachContent calls fn for every content of the message (text, image, contact...) that accepts a contextInfo.
func eachContent(msg *waProto.Message, fn func(content protoreflect.Message, contextInfo protoreflect.FieldDescriptor)) {
	if msg == nil {
		return
	}
	msg.ProtoReflect().Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if fd.Kind() == protoreflect.MessageKind && !fd.IsList() && !fd.IsMap() {
			if ctxField := fd.Message().Fields().ByName("contextInfo"); ctxField != nil {
				fn(v.Message(), ctxField)
			}
		}
		return true
	})
}

// setTimer writes the timer into the message (including the HD copy of a photo/video). Reactions, pins and deletes
// have no contextInfo and stay as they are.
func setTimer(msg *waProto.Message, t chatTimer) {
	if msg == nil || t.seconds == 0 {
		return
	}
	if msg.Conversation != nil { // plain text has nowhere to carry the timer
		msg.ExtendedTextMessage = &waProto.ExtendedTextMessage{Text: msg.Conversation}
		msg.Conversation = nil
	}
	eachContent(msg, func(content protoreflect.Message, field protoreflect.FieldDescriptor) {
		ctx, ok := content.Mutable(field).Message().Interface().(*waProto.ContextInfo)
		if !ok {
			return
		}
		ctx.Expiration = proto.Uint32(t.seconds)
		if t.settingTS > 0 {
			ctx.EphemeralSettingTimestamp = proto.Int64(t.settingTS)
		}
	})
	setTimer(msg.GetAssociatedChildMessage().GetMessage(), t)
}

// timerOf returns the chat's current timer. A failed group query falls back to the last known value: a missing timer
// must never stop a send.
func timerOf(client *whatsmeow.Client, store *MessageStore, chat types.JID) chatTimer {
	chat = normalizeChat(client, chat)
	if chat.Server == types.GroupServer {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if info, err := client.GetGroupInfo(ctx, chat); err == nil {
			saveGroupTimer(store, chat, info.GroupEphemeral, time.Now())
		}
	}
	return storedTimer(store, chat.String())
}

func saveGroupTimer(store *MessageStore, chat types.JID, e types.GroupEphemeral, seenAt time.Time) {
	var t chatTimer
	if e.IsEphemeral {
		t.seconds = e.DisappearingTimer
	}
	if store != nil {
		saveTimer(store, chat.String(), t, seenAt)
	}
}

var disappearingTimers = map[string]time.Duration{
	"off": whatsmeow.DisappearingTimerOff, "24h": whatsmeow.DisappearingTimer24Hours,
	"7d": whatsmeow.DisappearingTimer7Days, "90d": whatsmeow.DisappearingTimer90Days,
}

func disappearingLabel(e types.GroupEphemeral) string {
	if !e.IsEphemeral || e.DisappearingTimer == 0 {
		return "off"
	}
	d := time.Duration(e.DisappearingTimer) * time.Second
	for label, t := range disappearingTimers {
		if t == d {
			return label
		}
	}
	return d.String()
}
