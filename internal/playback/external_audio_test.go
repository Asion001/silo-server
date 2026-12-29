package playback

import (
	"slices"
	"strings"
	"testing"

	"github.com/Silo-Server/silo-server/internal/models"
)

func TestBuildFFmpegArgsMapsExternalAudioInput(t *testing.T) {
	args := buildFFmpegArgs(TranscodeOpts{
		InputPath: "/media/Film.mkv", OutputDir: t.TempDir(), TargetCodecVideo: "copy", TargetCodecAudio: "aac",
		SourceVideoCodec: "h264", AudioTrackIndex: 2, AudioInputPath: "/media/Film.uk.mka", SeekSeconds: 12.5,
	})
	joined := strings.Join(args, " ")
	inputs := 0
	for i, arg := range args {
		if arg == "-i" {
			inputs++
			if inputs == 2 && args[i+1] != "/media/Film.uk.mka" {
				t.Fatalf("second input = %q, want the external audio file: %s", args[i+1], joined)
			}
		}
	}
	if inputs != 2 {
		t.Fatalf("got %d inputs, want 2: %s", inputs, joined)
	}
	if !strings.Contains(joined, "-map 1:a:0") || strings.Contains(joined, "0:a:2") {
		t.Fatalf("audio map should read the external input: %s", joined)
	}
	// The external input is seeked like the video so the two stay in sync.
	second := slices.Index(args, "/media/Film.uk.mka")
	if !slices.Contains(args[slices.Index(args, "/media/Film.mkv"):second], "-ss") {
		t.Fatalf("external input is not seeked: %s", joined)
	}
}

func TestOriginalNeverPlaysExternalAudio(t *testing.T) {
	file := &models.MediaFile{FilePath: "/media/Film.mkv", AudioTracks: []models.AudioTrack{
		{Codec: "aac", Language: "en", Default: true},
		{Codec: "ac3", Language: "uk", External: true, FileName: "Film.uk.ac3", Default: true},
	}}
	if originalPlaysAudioV3(file, SourceDescriptorV3{}, 1, StartRequestV3{}) {
		t.Fatal("the original file was allowed to play an external audio track")
	}
	if got := playedAudioIndexV3(file, -1); got != 0 {
		t.Fatalf("container default = %d, want the embedded track 0", got)
	}
	if got := file.ExternalAudioPath(1); got != "/media/Film.uk.ac3" {
		t.Fatalf("ExternalAudioPath = %q", got)
	}
}

func TestPreparedTracksCarryExternalAudio(t *testing.T) {
	file := &models.MediaFile{FilePath: "/media/Film.mkv", CodecAudio: "aac", AudioTracks: []models.AudioTrack{
		{Codec: "aac", Language: "en"},
		{Codec: "aac", Language: "uk", External: true, FileName: "Film.uk.m4a"},
		{Codec: "aac", Language: "fr"},
	}}
	plan := PlanPreparedTracks(file, PreparedAudioCopy, 1)
	if len(plan.Audio) != 3 || plan.Audio[1].InputPath != "/media/Film.uk.m4a" || !plan.Audio[1].Default {
		t.Fatalf("prepared audio = %+v, want the external track as the default second track", plan.Audio)
	}
	args := buildPrepareFileArgs(TranscodeOpts{InputPath: file.FilePath, TargetCodecVideo: "copy", TargetCodecAudio: PreparedAudioCopy, PreparedTracks: plan}, "/out/a.mp4")
	joined := strings.Join(args, " ")
	for _, want := range []string{"-i /media/Film.uk.m4a", "-map 0:a:0 -map 1:a:0 -map 0:a:2"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args missing %q: %s", want, joined)
		}
	}
}
