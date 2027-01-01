package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	waCommon "go.mau.fi/whatsmeow/proto/waCommon"
	waSyncAction "go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// "Limpar conversa", like WhatsApp Web / the phone: every message of the chat disappears from MY devices (app state
// regular_high, one mutation, synced to the phone); the chat stays in the list and nobody else is notified.
// Optionally keeps starred messages and deletes the media files from the phone.
// The local store keeps the text: messages get deleted_for_me_at and list_messages shows [APAGADA SÓ PARA MIM ...].

func clearChat(client *whatsmeow.Client, messageStore *MessageStore, chatJID string, keepStarred, deleteMedia bool) (bool, string) {
	chat, err := types.ParseJID(chatJID)
	if err != nil {
		return false, fmt.Sprintf("chat_jid inválido: %v", err)
	}

	lastKey, lastTS := lastMessageOf(client, messageStore, chat)
	messageRange := &waSyncAction.SyncActionMessageRange{LastMessageTimestamp: proto.Int64(lastTS.Unix())}
	if lastKey != nil {
		messageRange.Messages = []*waSyncAction.SyncActionMessage{{Key: lastKey, Timestamp: proto.Int64(lastTS.Unix())}}
	}

	// Index as WhatsApp Web sends it: clearChat, jid, "0" when starred messages are kept ("1" deletes them too),
	// "1" to delete the media files from the device.
	starredFlag, mediaFlag := "1", "0"
	if keepStarred {
		starredFlag = "0"
	}
	if deleteMedia {
		mediaFlag = "1"
	}
	patch := appstate.PatchInfo{
		Type: appstate.WAPatchRegularHigh,
		Mutations: []appstate.MutationInfo{{
			Index:   []string{appstate.IndexClearChat, chat.String(), starredFlag, mediaFlag},
			Version: 6,
			Value: &waSyncAction.SyncActionValue{
				ClearChatAction: &waSyncAction.ClearChatAction{MessageRange: messageRange},
			},
		}},
	}
	if err := sendAppStateRetry(client, patch); err != nil {
		return false, fmt.Sprintf("falha ao limpar a conversa: %v", err)
	}

	n := markCleared(messageStore, chat.String(), keepStarred, time.Now())
	what := "todas as mensagens"
	if keepStarred {
		what = "todas as mensagens, menos as favoritas"
	}
	media := ""
	if deleteMedia {
		media = " e as mídias apagadas do celular"
	}
	return true, fmt.Sprintf("Conversa limpa (%s%s). %d mensagens guardadas aqui ficaram marcadas como apagadas só para mim; o texto continua na cópia local.",
		what, media, n)
}

// lastMessageOf returns the newest stored message of the chat, the range the phone sends when clearing/deleting it.
func lastMessageOf(client *whatsmeow.Client, messageStore *MessageStore, chat types.JID) (*waCommon.MessageKey, time.Time) {
	var lastID string
	var lastTS time.Time
	var fromMe bool
	err := messageStore.db.QueryRow(
		"SELECT id, timestamp, is_from_me FROM messages WHERE chat_jid = ? ORDER BY timestamp DESC LIMIT 1",
		chat.String()).Scan(&lastID, &lastTS, &fromMe)
	if err != nil {
		messageStore.db.QueryRow("SELECT last_message_time FROM chats WHERE jid = ?", chat.String()).Scan(&lastTS)
	}
	if lastTS.IsZero() {
		lastTS = time.Now()
	}
	var lastKey *waCommon.MessageKey
	if lastID != "" {
		lastKey = &waCommon.MessageKey{RemoteJID: proto.String(chat.String()), FromMe: proto.Bool(fromMe), ID: proto.String(lastID)}
		if !fromMe && chat.Server == types.GroupServer {
			if author, aerr := messageAuthor(client, messageStore, chat, lastID); aerr == nil {
				lastKey.Participant = proto.String(author.String())
			}
		}
	}
	return lastKey, lastTS
}

func markCleared(messageStore *MessageStore, chatJID string, keepStarred bool, at time.Time) int64 {
	q := "UPDATE messages SET deleted_for_me_at = ? WHERE chat_jid = ? AND deleted_for_me_at IS NULL"
	if keepStarred {
		q += " AND starred_at IS NULL"
	}
	res, err := messageStore.db.Exec(q, at, chatJID)
	if err != nil {
		return 0
	}
	n, _ := res.RowsAffected()
	return n
}

// handleClearChat records a "Limpar conversa" done on the phone (or another device). Full-sync replays are ignored:
// they would mark messages received after that old clear.
func handleClearChat(messageStore *MessageStore, v *events.ClearChat) {
	if v.FromFullSync {
		return
	}
	ts := v.Timestamp
	if ts.IsZero() {
		ts = time.Now()
	}
	// The event doesn't say whether starred messages were kept; the phone's default is to keep them.
	markCleared(messageStore, v.JID.String(), true, ts)
}

func registerClearRoutes(client *whatsmeow.Client, messageStore *MessageStore) {
	http.HandleFunc("/api/clear_chat", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			ChatJID     string `json:"chat_jid"`
			KeepStarred *bool  `json:"keep_starred"`
			DeleteMedia *bool  `json:"delete_media"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ChatJID == "" {
			http.Error(w, "chat_jid is required", http.StatusBadRequest)
			return
		}
		keep, media := true, true
		if req.KeepStarred != nil {
			keep = *req.KeepStarred
		}
		if req.DeleteMedia != nil {
			media = *req.DeleteMedia
		}
		w.Header().Set("Content-Type", "application/json")
		ok, msg := clearChat(client, messageStore, req.ChatJID, keep, media)
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
		}
		json.NewEncoder(w).Encode(SendMessageResponse{Success: ok, Message: msg})
	})
}
