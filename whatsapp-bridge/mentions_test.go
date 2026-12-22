package main

import (
	"strings"
	"testing"

	"go.mau.fi/whatsmeow/types"
)

func TestResolveMentions(t *testing.T) {
	pn := func(u string) types.JID { return types.NewJID(u, types.DefaultUserServer) }
	lid := func(u string) types.JID { return types.NewJID(u, types.HiddenUserServer) }
	lidGroup := []types.GroupParticipant{
		{JID: lid("111111111111111"), LID: lid("111111111111111"), PhoneNumber: pn("5527911112222")},
		{JID: lid("222222222222222"), LID: lid("222222222222222"), PhoneNumber: pn("557188887777")},
	}
	pnGroup := []types.GroupParticipant{{JID: pn("5527911112222"), LID: lid("111111111111111"), PhoneNumber: pn("5527911112222")}}
	cases := []struct {
		name, in, out, jids string
		members             []types.GroupParticipant
	}{
		{"phone", "@5527911112222, oi", "@111111111111111, oi", "111111111111111@lid", lidGroup},
		{"copied LID", "oi @111111111111111", "oi @111111111111111", "111111111111111@lid", lidGroup},
		{"plus sign", "(@+5527911112222)", "(@111111111111111)", "111111111111111@lid", lidGroup},
		{"ninth digit", "@5571988887777", "@222222222222222", "222222222222222@lid", lidGroup},
		{"two, adjacent and repeated", "@5527911112222 @557188887777 @111111111111111",
			"@111111111111111 @222222222222222 @111111111111111", "111111111111111@lid 222222222222222@lid", lidGroup},
		{"LID in phone group", "@111111111111111", "@5527911112222", "5527911112222@s.whatsapp.net", pnGroup},
		{"e-mail untouched", "a@12345678.com", "a@12345678.com", "", lidGroup},
	}
	for _, c := range cases {
		out, jids, err := resolveMentions(c.in, c.members)
		if err != nil || out != c.out || strings.Join(jids, " ") != c.jids {
			t.Errorf("%s: got %q %v %v", c.name, out, jids, err)
		}
	}
	if _, _, err := resolveMentions("@5527900000000 oi", lidGroup); err == nil {
		t.Error("a number outside the group must be refused")
	}
}
