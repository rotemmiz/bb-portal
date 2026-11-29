package extract

import "testing"

func TestNormalizeStable(t *testing.T) {
	pairs := [][2]string{
		{"retry 3 of 10 failed", "retry 7 of 10 failed"},
		{"bad value 0xdeadbeef at 0xCAFE1234", "bad value 0x12345678 at 0xABCDEF01"},
		{"id 123e4567-e89b-12d3-a456-426614174000 gone", "id 00000000-0000-0000-0000-000000000000 gone"},
		{`cannot open "a.txt"`, `cannot open "b.txt"`},
		{"cannot open 'a'", "cannot open 'bb cc'"},
		{"cannot read /tmp/x/y/z.txt", "cannot read /var/lib/q.dat"},
		{"at 2026-01-02T03:04:05.678Z died", "at 2027-11-12 13:14:15,001+0200 died"},
		{"[thread-12] stopped", "[thread-13] stopped"},
		{"digest 0123456789abcdef", "digest fedcba9876543210"},
	}
	for _, p := range pairs {
		a, b := Normalize(p[0]), Normalize(p[1])
		if a != b {
			t.Errorf("%q -> %q differs from %q -> %q", p[0], a, p[1], b)
		}
	}
}

func TestNormalizeKeepsWords(t *testing.T) {
	if got := Normalize("Couldn't find the decade"); got != "Couldn't find the decade" {
		t.Errorf("got %q", got)
	}
	if Normalize("failure A") == Normalize("failure B") {
		t.Error("distinct messages collapsed")
	}
}

func TestNormalizeSameHash(t *testing.T) {
	a := run(t, "ERROR connect to 10.0.0.1:8080 failed after 33ms\n", DefaultOptions())
	b := run(t, "ERROR connect to 10.0.0.2:9090 failed after 41ms\n", DefaultOptions())
	if a.Findings[0].Hash != b.Findings[0].Hash {
		t.Error("hashes differ")
	}
}

func TestNormalizeKeyValues(t *testing.T) {
	// Values of key=value pairs vary between runs.
	pairs := [][2]string{
		{"cache miss name=foo-cache size=12", "cache miss name=bar-cache size=7"},
		{"connect failed host=db-1.example.com:5432", "connect failed host=db-2.example.com:5433"},
		{"bad state (user=alice, role=admin)", "bad state (user=bob, role=viewer)"},
	}
	for _, p := range pairs {
		if a, b := Normalize(p[0]), Normalize(p[1]); a != b {
			t.Errorf("%q -> %q differs from %q -> %q", p[0], a, p[1], b)
		}
	}
	if got := Normalize("cache miss name=foo-cache"); got != "cache miss name=<v>" {
		t.Errorf("got %q", got)
	}
	// Messages that differ in more than the values stay apart.
	distinct := [][2]string{
		{"failed to open cache name=foo", "failed to close cache name=foo"},
		{"cache miss name=foo", "cache miss id=foo"},
		{"timeout reading name=a", "timeout writing name=b"},
	}
	for _, p := range distinct {
		if Normalize(p[0]) == Normalize(p[1]) {
			t.Errorf("%q and %q collapsed to %q", p[0], p[1], Normalize(p[0]))
		}
	}
}
