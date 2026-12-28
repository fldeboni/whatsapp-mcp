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

func TestCheckMentionAll(t *testing.T) {
	yes, no := true, false
	cases := []struct {
		name, in, out  string
		group          bool
		members        int
		admin          bool
		want           *bool
		all, wantError bool
	}{
		{"approved", "@all reunião", "@all reunião", true, 10, false, &yes, true, false},
		{"todos", "Oi, @Todos!", "Oi, @all!", true, 10, false, &yes, true, false},
		{"not approved", "@all oi", "", true, 10, false, &no, false, true},
		{"caller without the option", "@todos oi", "@todos oi", true, 10, false, nil, false, false},
		{"big group, not admin", "@all oi", "", true, 33, false, &yes, false, true},
		{"big group, admin", "@all oi", "@all oi", true, 33, true, &yes, true, false},
		{"limit", "@all oi", "@all oi", true, 32, false, &yes, true, false},
		{"approved without token", "oi", "", true, 10, false, &yes, false, true},
		{"outside a group", "@all oi", "", false, 0, false, &yes, false, true},
		{"private chat, plain text", "@all oi", "@all oi", false, 0, false, &no, false, false},
		{"e-mail and longer word", "x@all.com @allan", "x@all.com @allan", true, 10, false, &no, false, false},
	}
	for _, c := range cases {
		out, all, err := checkMentionAll(c.in, c.group, c.members, c.admin, c.want)
		if (err != nil) != c.wantError || all != c.all || (err == nil && out != c.out) {
			t.Errorf("%s: got %q %v %v", c.name, out, all, err)
		}
	}
	if c := (mentionSet{all: true}).context(nil); c.GetNonJIDMentions() != 1 {
		t.Error("@all must set NonJIDMentions")
	}
	if (mentionSet{}).context(nil) != nil {
		t.Error("no mention and no reply must not create a context")
	}
}
