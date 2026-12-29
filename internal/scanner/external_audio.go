package scanner

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/Silo-Server/silo-server/internal/fspath"
	"github.com/Silo-Server/silo-server/internal/lang"
	"github.com/Silo-Server/silo-server/internal/mediaprobe"
	"github.com/Silo-Server/silo-server/internal/models"
)

// External audio tracks follow Jellyfin's naming for sidecar files: a file
// beside the video named for it, with dot-separated words after the video's
// name that give the language, flags and a title:
//
//	Film.mkv
//	Film.uk.mka                     Ukrainian
//	Film.English Commentary.en.mp3  English, titled "English Commentary"
//	Film.default.ru.Studio.ac3      Russian, default, titled "Studio"
//
// Releases also keep dubs in a folder beside the video ("Ukr Sound/",
// "Audio/", "Rus Sound/Studio/"); a file there named for the video is the
// video's too, and the folder names become its title. The language comes
// from the file's own metadata when it has one, otherwise from the name.

// externalAudioExtensions lists the audio sidecar extensions a scan reads.
var externalAudioExtensions = map[string]bool{
	".mka": true, ".ac3": true, ".eac3": true, ".ec3": true, ".dts": true,
	".dtshd": true, ".thd": true, ".truehd": true, ".aac": true, ".m4a": true,
	".mp3": true, ".flac": true, ".opus": true, ".ogg": true, ".oga": true,
	".wav": true, ".wma": true,
}

// externalAudioDirWords mark a folder beside the video that holds its dubs.
var externalAudioDirWords = []string{"sound", "audio", "dub", "voice", "звук", "озвуч", "аудио", "дубл"}

// externalAudioMaxDepth is how many folders below the video's a scan looks.
const externalAudioMaxDepth = 2

// externalAudioProbeTimeout bounds one sidecar probe.
const externalAudioProbeTimeout = 30 * time.Second

// IsExternalAudioSidecar reports whether path names a file audio sidecar
// discovery reads.
func IsExternalAudioSidecar(path string) bool {
	return externalAudioExtensions[strings.ToLower(filepath.Ext(path))] && !SkippedFileName(path)
}

func isExternalAudioDir(name string) bool {
	lower := strings.ToLower(name)
	for _, word := range externalAudioDirWords {
		if strings.Contains(lower, word) {
			return true
		}
	}
	return false
}

// externalAudioCandidate is a sidecar named for a video, before probing.
type externalAudioCandidate struct {
	// rel is the path relative to the video's folder, with forward slashes.
	rel    string
	suffix string
	// dirs are the folders between the video's and the file.
	dirs []string
}

// detectExternalAudio lists the audio sidecars of the video at videoPath.
func detectExternalAudio(videoPath string) ([]externalAudioCandidate, error) {
	dir := filepath.Dir(videoPath)
	mediaBase := stripExtension(filepath.Base(videoPath))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("external audio: read dir %s: %w", dir, err)
	}
	var videos []string
	for _, entry := range entries {
		if !entry.IsDir() && SupportsVideoFile(filepath.Join(dir, entry.Name())) {
			videos = append(videos, stripExtension(entry.Name()))
		}
	}
	var found []externalAudioCandidate
	var walk func(rel []string, entries []os.DirEntry)
	walk = func(rel []string, entries []os.DirEntry) {
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() {
				if SkippedDirName(name) || len(rel) >= externalAudioMaxDepth || len(rel) == 0 && !isExternalAudioDir(name) {
					continue
				}
				childRel := append(slices.Clone(rel), name)
				children, err := os.ReadDir(filepath.Join(dir, filepath.Join(childRel...)))
				if err != nil {
					continue
				}
				walk(childRel, children)
				continue
			}
			if !IsExternalAudioSidecar(name) {
				continue
			}
			suffix, ok := sidecarSuffix(mediaBase, stripExtension(name), videos)
			if !ok {
				continue
			}
			found = append(found, externalAudioCandidate{
				rel:    filepath.ToSlash(filepath.Join(append(slices.Clone(rel), name)...)),
				suffix: suffix,
				dirs:   rel,
			})
		}
	}
	walk(nil, entries)
	slices.SortFunc(found, func(a, b externalAudioCandidate) int { return strings.Compare(a.rel, b.rel) })
	return found, nil
}

// externalAudioPaths lists the relative paths of the detected sidecars.
func externalAudioCandidatePaths(candidates []externalAudioCandidate) []string {
	paths := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		paths = append(paths, candidate.rel)
	}
	return paths
}

// storedExternalAudioPaths lists the relative paths of a file's stored
// external tracks.
func storedExternalAudioPaths(tracks []models.AudioTrack) []string {
	var paths []string
	for _, track := range models.ExternalAudioTracks(tracks) {
		if track.FileName != "" {
			paths = append(paths, track.FileName)
		}
	}
	return paths
}

// externalAudioNameTags reads the language, default flag and title from a
// sidecar's suffix words and the folders it sits in, the way Jellyfin reads
// them: a word that is a language sets the language, "default" the default
// flag, and the other words make the title.
func externalAudioNameTags(suffix string, dirs []string) (language, title string, isDefault bool) {
	var titleWords []string
	for _, word := range strings.Split(suffix, ".") {
		word = strings.TrimSpace(word)
		switch strings.ToLower(word) {
		case "":
			continue
		case "default":
			isDefault = true
			continue
		case "forced", "foreign", "sdh", "cc":
			continue
		}
		if language == "" {
			if tag := lang.RegisteredTag(word); tag != "" {
				language = tag
				continue
			}
		}
		titleWords = append(titleWords, word)
	}
	var dirTitles []string
	for _, dir := range dirs {
		dirTitles = append(dirTitles, dir)
		if language == "" {
			language = languageFromWords(dir)
		}
	}
	title = strings.Join(titleWords, " ")
	if title == "" && len(dirs) > 0 {
		// "Ukr Sound/Studio" names the studio; a lone "Ukr Sound" is its own title.
		last := dirs[len(dirs)-1]
		if len(dirs) > 1 && isExternalAudioDir(last) {
			last = strings.Join(dirTitles, " / ")
		}
		title = last
	}
	return language, fspath.Display(title), isDefault
}

// languageFromWords returns the first word of s, split at anything that isn't
// a letter, that names a language ("Ukr Sound" is uk, "RUS" is ru).
func languageFromWords(s string) string {
	words := strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) })
	for _, word := range words {
		if len([]rune(word)) < 2 {
			continue
		}
		if tag := lang.RegisteredTag(word); tag != "" {
			return tag
		}
	}
	return ""
}

// probeExternalAudio reads the first audio stream of a sidecar file.
func probeExternalAudio(ctx context.Context, ffprobePath, path string) (*ffprobeStream, error) {
	ctx, cancel := context.WithTimeout(ctx, externalAudioProbeTimeout)
	defer cancel()
	//nolint:gosec // G204: ffprobe is the configured binary and path a file the scan found.
	cmd := exec.CommandContext(ctx, ffprobePath, "-v", "error", "-print_format", "json", "-show_streams", "-select_streams", "a:0", "file:"+path)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("ffprobe %s: %w", path, err)
	}
	var raw ffprobeOutput
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, fmt.Errorf("parse ffprobe output for %s: %w", path, err)
	}
	for i := range raw.Streams {
		if raw.Streams[i].CodecType == "audio" {
			return &raw.Streams[i], nil
		}
	}
	return nil, fmt.Errorf("no audio stream in %s", path)
}

// externalAudioTracks probes the detected sidecars of the video at videoPath
// and returns them as external audio tracks. A sidecar that can't be probed
// is left out.
func externalAudioTracks(ctx context.Context, ffprobePath, videoPath string, candidates []externalAudioCandidate) []models.AudioTrack {
	if ffprobePath == "" {
		ffprobePath = "ffprobe"
	}
	dir := filepath.Dir(videoPath)
	var tracks []models.AudioTrack
	for _, candidate := range candidates {
		path := filepath.Join(dir, filepath.FromSlash(candidate.rel))
		stream, err := probeExternalAudio(ctx, ffprobePath, path)
		if err != nil {
			slog.WarnContext(ctx, "scanner: external audio probe failed", "component", "scanner", "path", path, "error", err)
			continue
		}
		nameLanguage, nameTitle, isDefault := externalAudioNameTags(candidate.suffix, candidate.dirs)
		language := lang.CompatibleTag(stream.Tags["language"])
		if language == "" || strings.EqualFold(language, "und") {
			language = nameLanguage
		}
		embeddedTitle := strings.TrimSpace(stream.Tags["title"])
		title := firstNonEmpty(nameTitle, embeddedTitle, stream.CodecLongName, strings.ToUpper(stream.CodecName))
		tracks = append(tracks, models.AudioTrack{
			Title:         title,
			EmbeddedTitle: firstNonEmpty(embeddedTitle, nameTitle),
			Language:      language,
			Codec:         stream.CodecName,
			Profile:       stream.Profile,
			Layout:        stream.ChannelLayout,
			Channels:      stream.Channels,
			Bitrate:       mediaprobe.StreamBitrateKbps(*stream),
			SampleRate:    parseNumeric(stream.SampleRate),
			BitDepth:      parseBitDepth(*stream),
			Default:       isDefault,
			External:      true,
			FileName:      candidate.rel,
		})
	}
	return tracks
}

// attachExternalAudio appends the video's audio sidecars to the probed
// tracks of mf. It runs after a probe, so the embedded tracks are current.
func (s *Scanner) attachExternalAudio(ctx context.Context, mf *models.MediaFile) {
	if mf == nil || s.ffprobePath == "" || fspath.IsRelayed(mf.FilePath) || len(mf.VideoTracks) == 0 {
		return
	}
	candidates, err := detectExternalAudio(mf.FilePath)
	if err != nil {
		slog.WarnContext(ctx, "scanner: external audio detection failed", "component", "scanner", "path", mf.FilePath, "error", err)
		return
	}
	if len(candidates) == 0 {
		return
	}
	embedded := models.EmbeddedAudioTracks(mf.AudioTracks)
	mf.AudioTracks = append(embedded, externalAudioTracks(ctx, s.ffprobePath, mf.FilePath, candidates)...)
}

// externalAudioChanged reports whether the sidecars beside a stored video
// differ from the ones its row lists. A failed listing reports no change.
func externalAudioChanged(videoPath string, stored []string) bool {
	if fspath.IsRelayed(videoPath) {
		return false
	}
	candidates, err := detectExternalAudio(videoPath)
	if err != nil {
		return false
	}
	return !sameStringSet(stored, externalAudioCandidatePaths(candidates))
}

// externalAudioChangedReason is the scan reason for a changed set of audio
// sidecars. It re-probes the video, which attaches the current sidecars.
const externalAudioChangedReason = "external_audio_changed"
