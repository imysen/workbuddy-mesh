package center

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestLargeModelAndPromptSettings(t *testing.T) {
	s := fixture(t)
	b, _ := testConsole(t, s)
	var pol policy
	b.call("GET", "/policy", "", 200, &pol)
	var allowed, blocked []string
	for i := range 260 {
		id := strings.Repeat("model-", 12) + strconv.Itoa(i)
		if i == 0 {
			id += strings.Repeat("x", 160)
		}
		allowed = append(allowed, id)
		blocked = append(blocked, "blocked-"+id)
		pol.Advanced.Aliases["alias-"+strconv.Itoa(i)] = id
		pol.Advanced.Prices[id] = price{rate{1, 2, 3}, rate{4, 5, 6}}
	}
	b.call("PUT", "/policy", jsonText(pol), 200, nil)
	var got policy
	b.call("GET", "/policy", "", 200, &got)
	if len(got.Advanced.Aliases) != len(allowed) || got.Advanced.Aliases["alias-0"] != allowed[0] || got.Advanced.Prices[allowed[259]].OffPeak.Output != 6 {
		t.Fatal("large alias or price table was truncated")
	}
	const path = "/settings/requests"
	rules := requestPolicy{Version: 1, Mode: "append", Prompt: strings.Repeat("文", 6000), Identity: strings.Repeat("x", 1500), ReplaceIdentity: true, History: 1200, Blocked: blocked}
	b.call("PUT", path, jsonText(rules), 200, nil)
	var saved requestPolicy
	b.call("GET", path, "", 200, &saved)
	if saved.Prompt != rules.Prompt || saved.Identity != rules.Identity || saved.History != rules.History || !slices.Equal(saved.Blocked, blocked) {
		t.Fatal("large prompt settings were truncated")
	}
	var result struct{ Key apiKey }
	b.call("POST", "/keys", jsonText(apiKeyInputForTest(allowed)), 201, &result)
	if !slices.Equal(result.Key.Models, allowed) {
		t.Fatal("model permissions were truncated")
	}
	for _, invalid := range [][]string{{blocked[259]}, {"*"}, {"cn:m", "m"}} {
		b.call("POST", "/keys", jsonText(apiKeyInputForTest(invalid)), 400, nil)
	}
	saved.History = -1
	b.call("PUT", path, jsonText(saved), 400, nil)
	saved.History = 0
	saved.Prompt = strings.Repeat("x", 128<<10)
	w := b.call("PUT", path, jsonText(saved), 413, nil)
	if !strings.Contains(w.Body.String(), "128 KiB") {
		t.Fatal("administrative size limit was misreported as malformed JSON")
	}
}

func apiKeyInputForTest(models []string) map[string]any {
	return map[string]any{"name": "catalog", "models": models}
}
