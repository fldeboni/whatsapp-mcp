package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// "Sair do grupo" and, optionally, "Apagar grupo" (the chat leaves my list on every device; media files too).
// Nobody else loses anything: the group goes on for the other members. It can't be undone, so the caller must
// repeat the group's name: a wrong JID then stops before leaving.
func leaveGroup(client *whatsmeow.Client, messageStore *MessageStore, jid types.JID, confirmName string, deleteChat bool) (map[string]any, error) {
	ctx := context.Background()
	info, err := client.GetGroupInfo(ctx, jid)
	if err != nil {
		return nil, fmt.Errorf("não consegui ler o grupo, nada foi feito: %v", err)
	}
	if !sameGroupName(confirmName, info.Name) {
		return nil, fmt.Errorf("nada foi feito: este grupo se chama %q, não %q. Confira com o usuário", info.Name, confirmName)
	}
	lastKey, lastTS := lastMessageOf(client, messageStore, jid)
	if err := client.LeaveGroup(ctx, jid); err != nil {
		return nil, fmt.Errorf("falha ao sair do grupo: %v", err)
	}
	res := map[string]any{"success": true, "name": info.Name, "left": true, "chat_deleted": false}
	if !deleteChat {
		return res, nil
	}
	time.Sleep(2 * time.Second) // let the "você saiu" notice reach the phone before deleting
	patch := appstate.BuildDeleteChat(jid, lastTS, lastKey, true)
	patch.Mutations[0].Value.DeleteChatAction.MessageRange.LastSystemMessageTimestamp = proto.Int64(time.Now().Unix())
	if err := sendAppStateRetry(client, patch); err != nil {
		res["success"] = false
		res["message"] = fmt.Sprintf("saí do grupo, mas não consegui apagar a conversa: %v. Dá para apagar pelo celular", err)
		return res, nil
	}
	markCleared(messageStore, jid.String(), false, time.Now())
	res["chat_deleted"] = true
	return res, nil
}

func sameGroupName(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	return a != "" && strings.EqualFold(a, b)
}
