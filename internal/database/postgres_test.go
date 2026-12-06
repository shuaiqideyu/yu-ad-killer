package database

import "testing"

func TestBotSchema(t *testing.T) {
	got, err := BotSchema(8339636502)
	if err != nil || got != "bot_8339636502" {
		t.Fatalf("schema = %q %v", got, err)
	}
	if _, err := BotSchema(0); err == nil {
		t.Fatal("0 不是合法 bot id")
	}
}

func TestDSNWithSearchPath(t *testing.T) {
	got, err := dsnWithSearchPath("postgres://chavipbot:pw@127.0.0.1:5432/chavipbot", "bot_1")
	if err != nil {
		t.Fatal(err)
	}
	if !containsAll(got, "search_path=bot_1", "application_name=chavipbot", "sslmode=disable") {
		t.Fatalf("dsn = %s", got)
	}
}

func containsAll(s string, parts ...string) bool {
	for _, p := range parts {
		if !contains(s, p) {
			return false
		}
	}
	return true
}

func contains(s, part string) bool {
	return len(s) >= len(part) && (s == part || len(part) == 0 || indexOf(s, part) >= 0)
}

func indexOf(s, part string) int {
	for i := 0; i+len(part) <= len(s); i++ {
		if s[i:i+len(part)] == part {
			return i
		}
	}
	return -1
}
