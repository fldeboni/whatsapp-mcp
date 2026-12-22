package main

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

var mentionPattern = regexp.MustCompile(`(^|[^\w.@])@\+?(\d{8,15})\b`)

// buildMentions turns "@<number>" tokens of a group message into real mentions. The number may be the phone or the
// internal WhatsApp ID (LID), which is what list_messages shows for mentions received, so it often gets copied.
// Each number is matched against the group members and written the way the group addresses people. A number that
// is nobody in the group is an error: sending it would show a raw number and notify no one.
func buildMentions(client *whatsmeow.Client, chat types.JID, text string) (string, []string, error) {
	if chat.Server != types.GroupServer || !mentionPattern.MatchString(text) {
		return text, nil, nil
	}
	info, err := client.GetGroupInfo(context.Background(), chat)
	if err != nil {
		return text, nil, fmt.Errorf("não consegui conferir os membros do grupo para marcar as pessoas (%v); nada foi enviado, tente de novo", err)
	}
	ctx := context.Background()
	members := make([]types.GroupParticipant, len(info.Participants))
	for i, p := range info.Participants {
		if p.JID.Server == types.HiddenUserServer && p.LID.IsEmpty() {
			p.LID = p.JID
		} else if p.JID.Server == types.DefaultUserServer && p.PhoneNumber.IsEmpty() {
			p.PhoneNumber = p.JID
		}
		if p.PhoneNumber.IsEmpty() && !p.LID.IsEmpty() {
			p.PhoneNumber, _ = client.Store.LIDs.GetPNForLID(ctx, p.LID)
		}
		if p.LID.IsEmpty() && !p.PhoneNumber.IsEmpty() {
			p.LID, _ = client.Store.LIDs.GetLIDForPN(ctx, p.PhoneNumber)
		}
		members[i] = p
	}
	return resolveMentions(text, members)
}

// resolveMentions is the part of buildMentions that does not need the network.
func resolveMentions(text string, members []types.GroupParticipant) (string, []string, error) {
	byNumber := map[string]types.JID{}
	for _, p := range members {
		target := p.JID.ToNonAD()
		for _, id := range []types.JID{p.JID, p.LID, p.PhoneNumber} {
			if !id.IsEmpty() {
				byNumber[id.User] = target
			}
		}
		if alt := brazilNinthDigit(p.PhoneNumber.User); alt != "" {
			if _, taken := byNumber[alt]; !taken {
				byNumber[alt] = target
			}
		}
	}
	var mentioned, unknown []string
	seen := map[string]bool{}
	out := mentionPattern.ReplaceAllStringFunc(text, func(tok string) string {
		parts := mentionPattern.FindStringSubmatch(tok)
		target, ok := byNumber[parts[2]]
		if !ok {
			unknown = append(unknown, "@"+parts[2])
			return tok
		}
		if !seen[target.String()] {
			seen[target.String()] = true
			mentioned = append(mentioned, target.String())
		}
		return parts[1] + "@" + target.User
	})
	if len(unknown) > 0 {
		return text, nil, fmt.Errorf("nada foi enviado: %s não é membro deste grupo, a marcação sairia errada. "+
			"Confira o telefone com get_group_info", strings.Join(unknown, ", "))
	}
	return out, mentioned, nil
}

// brazilNinthDigit gives the other spelling of a Brazilian mobile number (with/without the 9 after the area code):
// WhatsApp keeps older accounts registered without it.
func brazilNinthDigit(phone string) string {
	if !strings.HasPrefix(phone, "55") {
		return ""
	}
	switch {
	case len(phone) == 13 && phone[4] == '9':
		return phone[:4] + phone[5:]
	case len(phone) == 12 && phone[4] >= '6':
		return phone[:4] + "9" + phone[4:]
	}
	return ""
}
