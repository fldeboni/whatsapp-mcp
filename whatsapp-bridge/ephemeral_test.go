package main

import (
	"database/sql"
	"testing"
	"time"

	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func TestSetTimer(t *testing.T) {
	week := chatTimer{604800, 1700000000}

	text := &waProto.Message{Conversation: proto.String("oi")}
	setTimer(text, week)
	if text.Conversation != nil || text.GetExtendedTextMessage().GetText() != "oi" ||
		text.GetExtendedTextMessage().GetContextInfo().GetExpiration() != 604800 ||
		text.GetExtendedTextMessage().GetContextInfo().GetEphemeralSettingTimestamp() != 1700000000 {
		t.Errorf("plain text: %v", text)
	}

	reply := &waProto.Message{ImageMessage: &waProto.ImageMessage{Caption: proto.String("x"),
		ContextInfo: &waProto.ContextInfo{StanzaID: proto.String("ABC"), MentionedJID: []string{"1@lid"}}}}
	setTimer(reply, week)
	ctx := reply.GetImageMessage().GetContextInfo()
	if ctx.GetExpiration() != 604800 || ctx.GetStanzaID() != "ABC" || len(ctx.GetMentionedJID()) != 1 {
		t.Errorf("reply/mention lost: %v", ctx)
	}

	hd := &waProto.Message{AssociatedChildMessage: &waProto.FutureProofMessage{
		Message: &waProto.Message{ImageMessage: &waProto.ImageMessage{}}}}
	setTimer(hd, week)
	if hd.GetAssociatedChildMessage().GetMessage().GetImageMessage().GetContextInfo().GetExpiration() != 604800 {
		t.Errorf("HD copy without timer: %v", hd)
	}

	for name, m := range map[string]*waProto.Message{
		"document": {DocumentMessage: &waProto.DocumentMessage{}}, "audio": {AudioMessage: &waProto.AudioMessage{}},
		"video": {VideoMessage: &waProto.VideoMessage{}}, "contact": {ContactMessage: &waProto.ContactMessage{}},
		"contacts": {ContactsArrayMessage: &waProto.ContactsArrayMessage{}},
	} {
		setTimer(m, week)
		if got, ok := timerFromMessage(m); !ok || got != week {
			t.Errorf("%s: %v %v", name, got, ok)
		}
	}

	off := &waProto.Message{Conversation: proto.String("oi")}
	setTimer(off, chatTimer{})
	if off.GetConversation() != "oi" || off.ExtendedTextMessage != nil {
		t.Errorf("chat without timer must not change: %v", off)
	}
	reaction := &waProto.Message{ReactionMessage: &waProto.ReactionMessage{Text: proto.String("👍")}}
	before := proto.Clone(reaction)
	setTimer(reaction, week)
	if !proto.Equal(before, reaction) {
		t.Errorf("reaction changed: %v", reaction)
	}
}

func TestLearnTimer(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	store := &MessageStore{db: db}
	if err := createEphemeralTable(store); err != nil {
		t.Fatal(err)
	}
	chat := types.NewJID("5527999999999", types.DefaultUserServer)
	now := time.Unix(1700000000, 0)
	with := func(secs uint32) *waProto.Message {
		return &waProto.Message{ExtendedTextMessage: &waProto.ExtendedTextMessage{ContextInfo: &waProto.ContextInfo{Expiration: proto.Uint32(secs)}}}
	}
	check := func(step string, want uint32) {
		t.Helper()
		if got := storedTimer(store, chat.String()).seconds; got != want {
			t.Errorf("%s: %d, want %d", step, got, want)
		}
	}
	check("unknown chat", 0)
	learnTimer(store, chat, with(86400), now)
	check("learned", 86400)
	learnTimer(store, chat, &waProto.Message{Conversation: proto.String("oi")}, now.Add(time.Minute))
	check("message without timer says nothing", 86400)
	learnTimer(store, chat, with(604800), now.Add(-time.Hour))
	check("older message ignored", 86400)
	learnTimer(store, chat, &waProto.Message{ProtocolMessage: &waProto.ProtocolMessage{
		Type: waProto.ProtocolMessage_EPHEMERAL_SETTING.Enum(), EphemeralExpiration: proto.Uint32(0)}}, now.Add(time.Hour))
	check("turned off", 0)
}

func TestDisappearingLabel(t *testing.T) {
	for want, e := range map[string]types.GroupEphemeral{
		"off": {}, "24h": {IsEphemeral: true, DisappearingTimer: 86400},
		"7d": {IsEphemeral: true, DisappearingTimer: 604800}, "90d": {IsEphemeral: true, DisappearingTimer: 7776000},
	} {
		if got := disappearingLabel(e); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}
