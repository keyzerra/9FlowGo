package proxypool

import "testing"

func TestBypass(t *testing.T) {
	cases := []struct {
		list, host string
		want       bool
	}{
		{"*", "api.openai.com", true},
		{"openai.com", "api.openai.com", true},
		{"openai.com", "openai.com", true},
		{"openai.com", "notopenai.com", false},
		{".openai.com", "openai.com", true},
		{".openai.com", "x.openai.com", true},
		{"a.com, b.com", "B.COM", true},
		{"", "a.com", false},
	}
	for _, c := range cases {
		if got := Bypass(c.list, c.host); got != c.want {
			t.Errorf("Bypass(%q,%q)=%v want %v", c.list, c.host, got, c.want)
		}
	}
}

func TestNormalizeURL(t *testing.T) {
	ok := map[string]string{
		"127.0.0.1:7890":               "http://127.0.0.1:7890",
		"http://h/path?x=1":            "http://h",
		"socks://h:1080":               "socks5://h:1080",
		"SOCKS5://u:p@h:1080":          "socks5://u:p@h:1080",
		"https://proxy.example.com/":   "https://proxy.example.com",
		"socks5h://proxy.example:1080": "socks5h://proxy.example:1080",
	}
	for in, want := range ok {
		got, err := NormalizeURL(in)
		if err != nil || got != want {
			t.Errorf("NormalizeURL(%q)=%q,%v want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "socks4://h:1", "ftp://h", "http://"} {
		if _, err := NormalizeURL(bad); err == nil {
			t.Errorf("NormalizeURL(%q) should fail", bad)
		}
	}
	if got := RedactURL("http://user:pw@h:1"); got != "http://user:****@h:1" {
		t.Errorf("RedactURL=%q", got)
	}
}
