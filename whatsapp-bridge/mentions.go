package main

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

var mentionPattern = regexp.MustCompile(`(^|[^\w.@])@\+?(\d{8,15})\b`)

// mentionAllPattern is the "@all" / "@todos" token. The phones expect "@all" in the text, whatever the language.
var mentionAllPattern = regexp.MustCompile(`(?i)(^|[^\w.@])@(?:all|todos)\b`)

// Above this size WhatsApp only lets admins mention everyone.
const mentionAllMemberLimit = 32

// mentionSet is who a message mentions: people one by one and/or the whole group.
type mentionSet struct {
	jids []string
	all  bool
}

// context adds the mentions to ctx (the quoted message, may be nil). nil means the message needs no context.
func (m mentionSet) context(ctx *waProto.ContextInfo) *waProto.ContextInfo {
	if len(m.jids) == 0 && !m.all {
		return ctx
	}
	if ctx == nil {
		ctx = &waProto.ContextInfo{}
	}
	ctx.MentionedJID = m.jids
	if m.all {
		ctx.NonJIDMentions = proto.Uint32(1)
	}
	return ctx
}

// checkMentionAll decides whether "@all" may notify the whole group. want: true = the user approved it;
// false = refuse, telling how many people it would notify; nil = caller that does not know the option (the text goes as is).
func checkMentionAll(text string, isGroup bool, members int, amAdmin bool, want *bool) (string, bool, error) {
	has := mentionAllPattern.MatchString(text)
	switch {
	case want == nil || (!*want && (!has || !isGroup)):
		return text, false, nil
	case !isGroup:
		return text, false, fmt.Errorf("nada foi enviado: marcar todos só funciona em grupo")
	case !has:
		return text, false, fmt.Errorf("nada foi enviado: para marcar todos, escreva @all no texto")
	case members > mentionAllMemberLimit && !amAdmin:
		return text, false, fmt.Errorf("nada foi enviado: em grupo com mais de %d pessoas (este tem %d) o WhatsApp só deixa admin marcar todos, "+
			"e você não é admin deste", mentionAllMemberLimit, members)
	case !*want:
		return text, false, fmt.Errorf("nada foi enviado: @all vai notificar as %d pessoas do grupo. Diga isso ao usuário, espere o ok e "+
			"envie de novo com mention_all=true (ou tire o @ do texto)", members-1)
	}
	return mentionAllPattern.ReplaceAllString(text, "${1}@all"), true, nil
}

// buildMentions turns "@<number>" tokens of a group message into real mentions. The number may be the phone or the
// internal WhatsApp ID (LID), which is what list_messages shows for mentions received, so it often gets copied.
// Each number is matched against the group members and written the way the group addresses people. A number that
// is nobody in the group is an error: sending it would show a raw number and notify no one.
// "@all" (or "@todos") mentions the whole group when mentionAll allows it (see checkMentionAll).
func buildMentions(client *whatsmeow.Client, chat types.JID, text string, mentionAll *bool) (string, mentionSet, error) {
	none := mentionSet{}
	isGroup := chat.Server == types.GroupServer
	if !isGroup || (!mentionPattern.MatchString(text) && !mentionAllPattern.MatchString(text)) {
		_, _, err := checkMentionAll(text, isGroup, 0, false, mentionAll)
		return text, none, err
	}
	info, err := client.GetGroupInfo(context.Background(), chat)
	if err != nil {
		return text, none, fmt.Errorf("não consegui conferir os membros do grupo para marcar as pessoas (%v); nada foi enviado, tente de novo", err)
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
	amAdmin := false
	if client.Store.ID != nil {
		amAdmin = isGroupAdmin(members, client.Store.ID.User, client.Store.GetLID().User)
	}
	text, all, err := checkMentionAll(text, true, len(members), amAdmin, mentionAll)
	if err != nil {
		return text, none, err
	}
	text, jids, err := resolveMentions(text, members)
	return text, mentionSet{jids: jids, all: all}, err
}

func isGroupAdmin(members []types.GroupParticipant, phone, lid string) bool {
	for _, p := range members {
		if (p.PhoneNumber.User == phone || (lid != "" && p.LID.User == lid)) && (p.IsAdmin || p.IsSuperAdmin) {
			return true
		}
	}
	return false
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
