package translate

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

// resultEvent wraps response in agy's stream-json output: an init event
// followed by a result event carrying the given status.
func resultEvent(status, response string) string {
	b, err := json.Marshal(map[string]any{
		"event": "result",
		"result": map[string]any{
			"status":   status,
			"response": response,
		},
	})
	if err != nil {
		panic(err)
	}
	return `{"event":"init","init":{"model":"m"}}` + "\n" + string(b) + "\n"
}

// promptFrom decodes the prompt from the stream-json user message written
// to the subprocess's stdin.
func promptFrom(t *testing.T, stdin string) string {
	t.Helper()
	var msg struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(strings.TrimRight(stdin, "\n")), &msg); err != nil {
		t.Fatalf("stdin is not a JSON message: %v (%q)", err, stdin)
	}
	return msg.Message.Content
}

// wellFormedResponse builds a fake subprocess stdout response containing
// one delimited section per entry in translations, padded with whitespace
// around each marker/content to exercise trimming, wrapped in a successful
// stream-json result event.
func wellFormedResponse(translations []string) string {
	return resultEvent("SUCCESS", wellFormedText(translations))
}

func wellFormedText(translations []string) string {
	var b strings.Builder
	for i, tr := range translations {
		n := i + 1
		b.WriteString("  ")
		b.WriteString(beginMarker(n))
		b.WriteString("\n  ")
		b.WriteString(tr)
		b.WriteString("  \n")
		b.WriteString(endMarker(n))
		b.WriteString("  \n\n")
	}
	return b.String()
}

func TestNewTranslator_DefaultCommand(t *testing.T) {
	tr := NewTranslator("")
	if tr.command != defaultCommand {
		t.Fatalf("expected default command %q, got %q", defaultCommand, tr.command)
	}
}

func TestNewTranslator_CustomCommand(t *testing.T) {
	tr := NewTranslator("my-fake-agy")
	if tr.command != "my-fake-agy" {
		t.Fatalf("expected command %q, got %q", "my-fake-agy", tr.command)
	}
}

// TestTranslate_PromptAssembly references AC-1: the assembled prompt
// contains the instruction, every input section, and one delimiter pair per
// section, in input order.
func TestTranslate_PromptAssembly(t *testing.T) {
	sections := []string{"Section one body text.", "Section two body text."}

	var capturedStdin string
	tr := NewTranslator("fake-command")
	tr.run = func(command string, args []string, stdin string) (string, error) {
		capturedStdin = promptFrom(t, stdin)
		return wellFormedResponse([]string{"translated one", "translated two"}), nil
	}

	if _, err := tr.Translate(sections); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !strings.Contains(capturedStdin, promptInstruction) {
		t.Fatalf("prompt does not contain the translation instruction: %q", capturedStdin)
	}

	idx0 := strings.Index(capturedStdin, sections[0])
	idx1 := strings.Index(capturedStdin, sections[1])
	if idx0 == -1 {
		t.Fatalf("prompt missing section 0 content")
	}
	if idx1 == -1 {
		t.Fatalf("prompt missing section 1 content")
	}
	if idx0 > idx1 {
		t.Fatalf("sections out of order in prompt: section 0 at %d, section 1 at %d", idx0, idx1)
	}

	for i := range sections {
		n := i + 1
		if !strings.Contains(capturedStdin, beginMarker(n)) {
			t.Fatalf("prompt missing begin marker for section %d", n)
		}
		if !strings.Contains(capturedStdin, endMarker(n)) {
			t.Fatalf("prompt missing end marker for section %d", n)
		}
	}
}

// TestTranslate_PromptInstructionMarkdownPreservation references AC-1: the
// assembled prompt instructs the model that section content is Markdown,
// that its syntax and structure must be reproduced unchanged, that only the
// human-readable text is translated, and that code content (inline and
// fenced) is left untranslated.
func TestTranslate_PromptInstructionMarkdownPreservation(t *testing.T) {
	sections := []string{"# Heading\n\nSome `inline code` and text."}

	var capturedStdin string
	tr := NewTranslator("fake-command")
	tr.run = func(command string, args []string, stdin string) (string, error) {
		capturedStdin = promptFrom(t, stdin)
		return wellFormedResponse([]string{"訳"}), nil
	}

	if _, err := tr.Translate(sections); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	for _, want := range []string{
		"Markdown",
		"structure",
		"unchanged",
		"inline code",
		"fenced code",
	} {
		if !strings.Contains(capturedStdin, want) {
			t.Fatalf("prompt missing markdown-preservation directive keyword %q in prompt: %q", want, capturedStdin)
		}
	}
}

// TestTranslate_OutputRecovery references AC-2: a well-formed fake response
// is split into the same number of translations, in order, with delimiters
// and padding whitespace removed.
func TestTranslate_OutputRecovery(t *testing.T) {
	sections := []string{"Body A", "Body B", "Body C"}
	want := []string{"訳A", "訳B", "訳C"}

	tr := NewTranslator("fake-command")
	tr.run = func(command string, args []string, stdin string) (string, error) {
		return wellFormedResponse(want), nil
	}

	got, err := tr.Translate(sections)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("expected %d translations, got %d: %v", len(want), len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("translation %d: expected %q, got %q", i, want[i], got[i])
		}
	}
}

// TestTranslate_SubprocessError references AC-3: subprocess non-zero exit
// yields an error; no translations are returned.
func TestTranslate_SubprocessError(t *testing.T) {
	tr := NewTranslator("fake-command")
	tr.run = func(command string, args []string, stdin string) (string, error) {
		return "", fmt.Errorf("agy failed: %w (stderr: boom)", errors.New("exit status 1"))
	}

	got, err := tr.Translate([]string{"Body"})
	if err == nil {
		t.Fatalf("expected an error, got nil")
	}
	if got != nil {
		t.Fatalf("expected no translations on error, got %v", got)
	}
}

// TestTranslate_EmptyOutput references AC-4: empty stdout, or a result
// event with an empty response, yields an error.
func TestTranslate_EmptyOutput(t *testing.T) {
	for name, out := range map[string]string{
		"empty stdout":   "   \n\t",
		"empty response": resultEvent("SUCCESS", "  \n"),
	} {
		t.Run(name, func(t *testing.T) {
			tr := NewTranslator("fake-command")
			tr.run = func(command string, args []string, stdin string) (string, error) {
				return out, nil
			}

			got, err := tr.Translate([]string{"Body"})
			if err == nil {
				t.Fatalf("expected an error for empty output, got nil")
			}
			if got != nil {
				t.Fatalf("expected no translations on error, got %v", got)
			}
		})
	}
}

// TestTranslate_ResultNotSuccess checks that a result event whose status is
// not SUCCESS yields an error carrying agy's error text, even when exit
// status was zero.
func TestTranslate_ResultNotSuccess(t *testing.T) {
	tr := NewTranslator("fake-command")
	tr.run = func(command string, args []string, stdin string) (string, error) {
		return `{"event":"result","result":{"status":"ERROR","response":"","error":"quota exhausted"}}` + "\n", nil
	}

	got, err := tr.Translate([]string{"Body"})
	if err == nil {
		t.Fatalf("expected an error, got nil")
	}
	if !strings.Contains(err.Error(), "quota exhausted") {
		t.Fatalf("expected the error to carry agy's error text, got %v", err)
	}
	if got != nil {
		t.Fatalf("expected no translations on error, got %v", got)
	}
}

// TestTranslate_MissingResultEvent checks that output without a result
// event yields an error.
func TestTranslate_MissingResultEvent(t *testing.T) {
	tr := NewTranslator("fake-command")
	tr.run = func(command string, args []string, stdin string) (string, error) {
		return `{"event":"init","init":{"model":"m"}}` + "\n" + wellFormedText([]string{"訳"}), nil
	}

	got, err := tr.Translate([]string{"Body"})
	if err == nil {
		t.Fatalf("expected an error, got nil (result: %v)", got)
	}
	if got != nil {
		t.Fatalf("expected no translations on error, got %v", got)
	}
}

// TestTranslate_MissingDelimiter references AC-5: a response missing one
// section's delimiters yields an error (never a silently shorter result).
func TestTranslate_MissingDelimiter(t *testing.T) {
	sections := []string{"Body A", "Body B"}

	tr := NewTranslator("fake-command")
	tr.run = func(command string, args []string, stdin string) (string, error) {
		// Only section 1's delimiters are present; section 2 is missing.
		return wellFormedResponse([]string{"訳A"}), nil
	}

	got, err := tr.Translate(sections)
	if err == nil {
		t.Fatalf("expected an error for a missing delimiter, got nil (result: %v)", got)
	}
	if got != nil {
		t.Fatalf("expected no translations on error, got %v", got)
	}
}

// TestTranslate_InvocationArgs references AC-6: the subprocess is invoked
// with the fixed translation arguments, "-p=" as the final argument so agy
// runs in print mode with an empty argv prompt, and the prompt sent on stdin
// as a single stream-json user message.
func TestTranslate_InvocationArgs(t *testing.T) {
	sections := []string{"Body A"}

	var gotCommand, gotStdin string
	var gotArgs []string
	tr := NewTranslator("fake-command-name")
	tr.run = func(command string, args []string, stdin string) (string, error) {
		gotCommand, gotArgs, gotStdin = command, args, stdin
		return wellFormedResponse([]string{"訳A"}), nil
	}

	if _, err := tr.Translate(sections); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if gotCommand != "fake-command-name" {
		t.Fatalf("expected command %q, got %q", "fake-command-name", gotCommand)
	}
	if len(gotArgs) == 0 || gotArgs[len(gotArgs)-1] != "-p=" {
		t.Fatalf("expected %q as the final argument, got %v", "-p=", gotArgs)
	}

	lines := strings.Split(strings.TrimRight(gotStdin, "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected one stream-json line on stdin, got %d: %q", len(lines), gotStdin)
	}
	var msg struct {
		Event   string `json:"event"`
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &msg); err != nil {
		t.Fatalf("stdin is not a JSON message: %v (%q)", err, gotStdin)
	}
	if msg.Event != "user" {
		t.Fatalf("expected event %q, got %q", "user", msg.Event)
	}
	if msg.Message.Content != buildPrompt(sections) {
		t.Fatalf("expected the message content to be the assembled prompt, got %q", msg.Message.Content)
	}
}

// TestDefaultArgs_AgyRoute pins the arguments that select the translation
// model and the stream-json input and output of agy's print mode.
func TestDefaultArgs_AgyRoute(t *testing.T) {
	args := defaultArgs()

	for _, pair := range []struct{ flag, value string }{
		{"--model", "gemini-4-hydrogen-medium"},
		{"--input-format", "stream-json"},
		{"--output-format", "stream-json"},
	} {
		idx := -1
		for i, a := range args {
			if a == pair.flag {
				idx = i
				break
			}
		}
		if idx == -1 {
			t.Fatalf("expected flag %q in args, got %v", pair.flag, args)
		}
		if idx+1 >= len(args) || args[idx+1] != pair.value {
			t.Fatalf("expected %q %q in args, got %v", pair.flag, pair.value, args)
		}
	}
}

// TestDefaultArgs_NotShared checks that each call returns a fresh slice, so
// one Translator cannot mutate the arguments of another.
func TestDefaultArgs_NotShared(t *testing.T) {
	first := defaultArgs()
	want := first[0]
	first[0] = "mutated"

	if second := defaultArgs(); second[0] != want {
		t.Fatalf("defaultArgs returned a shared slice: got %q after mutating an earlier result", second[0])
	}
}

// TestDefaultArgs_LockedDown pins the settings that keep agy from acting on
// instructions hidden in the release-note text: every tool permission is
// denied, nothing is allowed, and access outside the workspace is off.
func TestDefaultArgs_LockedDown(t *testing.T) {
	args := defaultArgs()

	hasSandbox := false
	settingsJSON := ""
	for i, a := range args {
		if a == "--sandbox" {
			hasSandbox = true
		}
		if a == "--settings" && i+1 < len(args) {
			settingsJSON = args[i+1]
		}
	}
	if !hasSandbox {
		t.Fatalf("expected --sandbox in args, got %v", args)
	}
	if settingsJSON == "" {
		t.Fatalf("expected --settings with a value in args, got %v", args)
	}

	var settings struct {
		AllowNonWorkspaceAccess *bool `json:"allowNonWorkspaceAccess"`
		Permissions             struct {
			Allow []string `json:"allow"`
			Deny  []string `json:"deny"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(settingsJSON), &settings); err != nil {
		t.Fatalf("--settings is not JSON: %v (%q)", err, settingsJSON)
	}
	if settings.AllowNonWorkspaceAccess == nil || *settings.AllowNonWorkspaceAccess {
		t.Fatalf("expected allowNonWorkspaceAccess false, got %q", settingsJSON)
	}
	if len(settings.Permissions.Allow) != 0 {
		t.Fatalf("expected no allowed permissions, got %v", settings.Permissions.Allow)
	}
	for _, want := range []string{
		"read_file(*)", "write_file(*)", "command(*)", "mcp(*)",
		"read_url(*)", "execute_url(*)", "download_url(*)", "unsandboxed(*)",
	} {
		found := false
		for _, d := range settings.Permissions.Deny {
			if d == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected %q in permissions.deny, got %v", want, settings.Permissions.Deny)
		}
	}
}

// TestRunSubprocess_EmptyTempDir checks that the subprocess runs in a fresh
// empty directory, not the caller's working directory, and that the
// directory is gone once the call returns.
func TestRunSubprocess_EmptyTempDir(t *testing.T) {
	out, err := runSubprocess("sh", []string{"-c", "pwd; ls -A"}, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected only the working directory in the output (empty dir), got %q", out)
	}
	dir := lines[0]

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if dir == cwd {
		t.Fatalf("expected the subprocess to run outside the caller's directory %q", cwd)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("expected the temp directory %q to be removed, stat err: %v", dir, err)
	}
}
