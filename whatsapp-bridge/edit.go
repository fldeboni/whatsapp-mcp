package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// Editing my own text messages, like the phone does ("Editar"). WhatsApp only accepts edits up to 15 minutes
// after sending; everyone sees the new text with the "Editada" label. The local store keeps the first text in
// original_content (same columns used for edits received from others), so list_messages shows [EDITADA ...].

const editWindow = 15 * time.Minute

func editMessage(client *whatsmeow.Client, messageStore *MessageStore, chatJID, id, newText string) (bool, string) {
	chat, err := types.ParseJID(chatJID)
	if err != nil {
		return false, fmt.Sprintf("chat_jid inválido: %v", err)
	}
	id = strings.TrimSpace(id)
	newText = strings.TrimSpace(newText)
	if id == "" || newText == "" {
		return false, "message_id e o novo texto são obrigatórios"
	}
	m, err := loadStoredMsg(messageStore, chat, id)
	if err != nil {
		return false, err.Error()
	}
	if !m.fromMe {
		return false, "só dá para editar mensagens enviadas por mim"
	}
	if m.mediaType != "" {
		return false, "só mensagens de texto podem ser editadas por aqui (esta é " + m.mediaType + ")"
	}
	if age := time.Since(m.ts); age > editWindow {
		return false, fmt.Sprintf("enviada em %s (há %d min): o WhatsApp só permite editar até 15 min depois do envio. "+
			"Alternativa: apagar para todos (delete_message) e enviar de novo", m.ts.Local().Format("02/01 15:04"), int(age.Minutes()))
	}
	if newText == m.content {
		return false, "o texto novo é igual ao atual"
	}
	edit := client.BuildEdit(chat, id, &waProto.Message{Conversation: proto.String(newText)})
	if _, err := client.SendMessage(context.Background(), chat, edit); err != nil {
		return false, fmt.Sprintf("falha ao editar: %v", err)
	}
	messageStore.db.Exec(
		`UPDATE messages SET original_content = COALESCE(original_content, content), content = ?, edited_at = ?
		 WHERE id = ? AND chat_jid = ?`, newText, time.Now(), id, chat.String())
	return true, "Mensagem editada (todos veem o texto novo com a marca \"Editada\")."
}

func registerEditRoutes(client *whatsmeow.Client, messageStore *MessageStore) {
	http.HandleFunc("/api/edit", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			ChatJID   string `json:"chat_jid"`
			MessageID string `json:"message_id"`
			Text      string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ChatJID == "" || req.MessageID == "" {
			http.Error(w, "chat_jid, message_id and text are required", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		ok, msg := editMessage(client, messageStore, req.ChatJID, req.MessageID, req.Text)
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
		}
		json.NewEncoder(w).Encode(SendMessageResponse{Success: ok, Message: msg})
	})
}
