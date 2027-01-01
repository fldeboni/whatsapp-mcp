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

// Editing my own text messages and the caption of my images, videos and documents, like the phone does
// ("Editar"). WhatsApp only accepts edits up to 15 minutes after sending; everyone sees the new text with the
// "Editada" label. The local store keeps the first text in
// original_content (same columns used for edits received from others), so list_messages shows [EDITADA ...].

const editWindow = 15 * time.Minute

func editMessage(client *whatsmeow.Client, messageStore *MessageStore, chatJID, id, newText string, mentionAll *bool) (bool, string) {
	chat, err := types.ParseJID(chatJID)
	if err != nil {
		return false, fmt.Sprintf("chat_jid inválido: %v", err)
	}
	id = strings.TrimSpace(id)
	newText = strings.TrimSpace(newText)
	if id == "" {
		return false, "message_id é obrigatório"
	}
	m, err := loadStoredMsg(messageStore, chat, id)
	if err != nil {
		return false, err.Error()
	}
	if !m.fromMe {
		return false, "só dá para editar mensagens enviadas por mim"
	}
	switch m.mediaType {
	case "", "image", "video", "document":
	default:
		return false, "esta mensagem é " + m.mediaType + ": só texto e legenda de imagem, vídeo ou documento podem ser editados"
	}
	if newText == "" && m.mediaType == "" {
		return false, "o novo texto é obrigatório"
	}
	if age := time.Since(m.ts); age > editWindow {
		return false, fmt.Sprintf("enviada em %s (há %d min): o WhatsApp só permite editar até 15 min depois do envio. "+
			"Alternativa: apagar para todos (delete_message) e enviar de novo", m.ts.Local().Format("02/01 15:04"), int(age.Minutes()))
	}
	if newText == m.content {
		return false, "o texto novo é igual ao atual"
	}
	newText, mentioned, err := buildMentions(client, chat, newText, mentionAll)
	if err != nil {
		return false, err.Error()
	}
	content, err := editedContent(messageStore, chat, id, m.mediaType, newText, mentioned)
	if err != nil {
		return false, err.Error()
	}
	setTimer(content, timerOf(client, messageStore, chat))
	edit := client.BuildEdit(chat, id, content)
	if _, err := client.SendMessage(context.Background(), chat, edit); err != nil {
		return false, fmt.Sprintf("falha ao editar: %v", err)
	}
	messageStore.db.Exec(
		`UPDATE messages SET original_content = COALESCE(original_content, content), content = ?, edited_at = ?
		 WHERE id = ? AND chat_jid = ?`, newText, time.Now(), id, chat.String())
	if m.mediaType != "" {
		return true, "Legenda editada (todos veem a legenda nova com a marca \"Editada\")."
	}
	return true, "Mensagem editada (todos veem o texto novo com a marca \"Editada\")."
}

// editedContent builds the new content of the edit. For media it is the same kind of message with the new
// caption, carrying the stored media fields so the phones keep showing the same file.
func editedContent(messageStore *MessageStore, chat types.JID, id, mediaType, caption string, mentioned mentionSet) (*waProto.Message, error) {
	ctxInfo := mentioned.context(nil)
	if mediaType == "" {
		if ctxInfo != nil {
			return &waProto.Message{ExtendedTextMessage: &waProto.ExtendedTextMessage{Text: proto.String(caption), ContextInfo: ctxInfo}}, nil
		}
		return &waProto.Message{Conversation: proto.String(caption)}, nil
	}
	var filename, url string
	var mediaKey, fileSHA, fileEncSHA []byte
	var length int64
	err := messageStore.db.QueryRow(
		`SELECT COALESCE(filename,''), COALESCE(url,''), media_key, file_sha256, file_enc_sha256, COALESCE(file_length,0)
		 FROM messages WHERE id = ? AND chat_jid = ?`, id, chat.String()).
		Scan(&filename, &url, &mediaKey, &fileSHA, &fileEncSHA, &length)
	if err != nil {
		return nil, fmt.Errorf("não achei os dados do arquivo desta mensagem: %v", err)
	}
	ulen := uint64(length)
	switch mediaType {
	case "image":
		return &waProto.Message{ImageMessage: &waProto.ImageMessage{
			Caption: proto.String(caption), URL: proto.String(url), MediaKey: mediaKey,
			FileSHA256: fileSHA, FileEncSHA256: fileEncSHA, FileLength: &ulen, ContextInfo: ctxInfo,
		}}, nil
	case "video":
		return &waProto.Message{VideoMessage: &waProto.VideoMessage{
			Caption: proto.String(caption), URL: proto.String(url), MediaKey: mediaKey,
			FileSHA256: fileSHA, FileEncSHA256: fileEncSHA, FileLength: &ulen, ContextInfo: ctxInfo,
		}}, nil
	default:
		return &waProto.Message{DocumentMessage: &waProto.DocumentMessage{
			Caption: proto.String(caption), URL: proto.String(url), MediaKey: mediaKey,
			FileSHA256: fileSHA, FileEncSHA256: fileEncSHA, FileLength: &ulen, ContextInfo: ctxInfo,
			FileName: proto.String(filename),
		}}, nil
	}
}

func registerEditRoutes(client *whatsmeow.Client, messageStore *MessageStore) {
	http.HandleFunc("/api/edit", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			ChatJID    string `json:"chat_jid"`
			MessageID  string `json:"message_id"`
			Text       string `json:"text"`
			MentionAll *bool  `json:"mention_all"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ChatJID == "" || req.MessageID == "" {
			http.Error(w, "chat_jid, message_id and text are required", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		ok, msg := editMessage(client, messageStore, req.ChatJID, req.MessageID, req.Text, req.MentionAll)
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
		}
		json.NewEncoder(w).Encode(SendMessageResponse{Success: ok, Message: msg})
	})
}
