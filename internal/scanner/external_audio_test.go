package scanner

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Silo-Server/silo-server/internal/models"
)

func TestDetectExternalAudio(t *testing.T) {
	dir := t.TempDir()
	write := func(rel string) {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{
		"Show S01E01.mkv",
		"Show S01E02.mkv",
		"Show S01E01.uk.mka",
		"Show S01E01.English Commentary.en.mp3",
		"Show S01E02.ru.mka",
		"Ukr Sound/Studio/Show S01E01.mka",
		"Featurettes/Show S01E01.mka",
		"Show S01E01.en.srt",
	} {
		write(rel)
	}
	found, err := detectExternalAudio(filepath.Join(dir, "Show S01E01.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Show S01E01.English Commentary.en.mp3", "Show S01E01.uk.mka", "Ukr Sound/Studio/Show S01E01.mka"}
	if got := externalAudioCandidatePaths(found); !slices.Equal(got, want) {
		t.Fatalf("detected %q, want %q", got, want)
	}
}

func TestExternalAudioNameTags(t *testing.T) {
	tests := []struct {
		suffix, wantLang, wantTitle string
		dirs                        []string
		wantDefault                 bool
	}{
		{suffix: ".uk", wantLang: "uk"},
		{suffix: ".English Commentary.en", wantLang: "en", wantTitle: "English Commentary"},
		{suffix: ".default.ru.Studio", wantLang: "ru", wantTitle: "Studio", wantDefault: true},
		{suffix: "", dirs: []string{"Ukr Sound", "Studio"}, wantLang: "uk", wantTitle: "Studio"},
		{suffix: "", dirs: []string{"RUS Sound"}, wantLang: "ru", wantTitle: "RUS Sound"},
	}
	for _, tt := range tests {
		language, title, isDefault := externalAudioNameTags(tt.suffix, tt.dirs)
		if language != tt.wantLang || title != tt.wantTitle || isDefault != tt.wantDefault {
			t.Errorf("externalAudioNameTags(%q, %q) = %q, %q, %v; want %q, %q, %v",
				tt.suffix, tt.dirs, language, title, isDefault, tt.wantLang, tt.wantTitle, tt.wantDefault)
		}
	}
}

func TestWithExternalAudioKeepsSidecarsAfterReprobe(t *testing.T) {
	previous := []models.AudioTrack{{Codec: "aac"}, {Codec: "ac3", External: true, FileName: "Film.uk.ac3"}}
	got := models.WithExternalAudio([]models.AudioTrack{{Codec: "eac3"}}, previous)
	if len(got) != 2 || got[0].Codec != "eac3" || !got[1].External {
		t.Fatalf("WithExternalAudio = %+v", got)
	}
}
