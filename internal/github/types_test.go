// SPDX-License-Identifier: Apache-2.0

package github

import "testing"

func TestUserIsBot(t *testing.T) {
	tests := []struct {
		user User
		want bool
	}{
		{User{Login: "litbot-9000"}, true},
		{User{Login: "bot123"}, true},
		{User{Login: "mybot_2"}, true},
		{User{Login: "renovatebot-1"}, true},
		{User{Login: "k8s-ci-robot"}, true},
		{User{Login: "ci-bot"}, true},
		{User{Login: "my_bot"}, true},
		{User{Login: "bot-ci"}, true},
		{User{Login: "bot_deploy"}, true},
		{User{Login: "dependabot[bot]"}, true},
		{User{Login: "x", Type: "Bot"}, true},
		{User{Login: "talbot"}, false},
		{User{Login: "abbott"}, false},
		{User{Login: "roboto"}, false},
		{User{Login: "botanist"}, false},
		{User{Login: "bottle-ninja"}, false},
		{User{Login: "alice"}, false},
		{User{Login: "robotics-fan"}, false},
		{User{Login: "Talbot"}, false},
	}
	for _, tt := range tests {
		if got := tt.user.IsBot(); got != tt.want {
			t.Errorf("User%+v.IsBot() = %v, want %v", tt.user, got, tt.want)
		}
	}
}
