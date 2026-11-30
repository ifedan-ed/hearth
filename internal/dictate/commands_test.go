package dictate

import "testing"

// The spoken commands as the models write them: bare (Deepgram), with the
// model's own punctuation around them (Whisper, MAI), and with none.
func TestApplyCommands(t *testing.T) {
	cases := []struct{ in, want string }{
		{"hello world", "hello world"},
		{"  Hello world.  ", "Hello world."},
		{"dear John comma thank you", "dear John, thank you"},
		{"Dear Dr. Adams, comma, the patient is stable, full stop, new paragraph. Is the echo booked?",
			"Dear Dr. Adams, the patient is stable.\n\nIs the echo booked?"},
		{" Dear Dr. Adams, The patient is stable, full stop new paragraph, is the echo booked question mark.",
			"Dear Dr. Adams, The patient is stable.\n\nIs the echo booked?"},
		{"first line new line second line", "first line\nSecond line"},
		{"Full stop. new paragraph", ".\n\n"},
		{"comma and then", ", and then"},
		{"is it ready Question Mark yes", "is it ready? Yes"},
		{"one New-Line two", "one\nTwo"},
		{"the newline character", "the\nCharacter"},
		{"commando unit", "commando unit"},
		{"", ""},
		{"élan full stop été", "élan. Été"},
	}
	for _, c := range cases {
		if got := ApplyCommands(c.in); got != c.want {
			t.Errorf("ApplyCommands(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
