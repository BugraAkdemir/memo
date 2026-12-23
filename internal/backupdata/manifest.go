// Package backupdata defines the portable user-data inventory shared by local
// export and encrypted cloud backup. Device identities and vendor OAuth files
// are deliberately outside this list.
package backupdata

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"memo/internal/apierr"
	"memo/internal/imgvault"
	"os"
	"path"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

type Source struct{ Entry, Path string }

const MaxFileBytes int64 = 200 << 20
const MaxTotalBytes int64 = 500 << 20

// settingsEntry is where Sources puts config.yaml.
const settingsEntry = "config/config.yaml"

// agentBackupsEntry is where Sources puts what the agent's undo keeps.
const agentBackupsEntry = "data/agent-backups/"

// maxUndoBytes is how large the agent's undo history may be to be part of a
// backup. It is a convenience, and with the copies of deleted folders in it it
// can grow past MaxTotalBytes by itself: then there would be no backup at all.
var maxUndoBytes int64 = 50 << 20

func tooLargeUndo(s Source) bool {
	if s.Entry != agentBackupsEntry {
		return false
	}
	var size int64
	_ = filepath.Walk(s.Path, func(_ string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() {
			size += info.Size()
		}
		return nil
	})
	return size > maxUndoBytes
}

// ErrTooLarge means the data does not fit into one backup.
var ErrTooLarge = errors.New("backup: archive exceeds restore size limit")

var RootFiles = []string{"providers.json", "orchestra.json", "permissions.json", "machine.key", "session.key", "telegram.json", "active_skills.json", "skills_imported.json", "livemode_engines.json", "stt_providers.json", "tts_providers.json"}
var DataDirectories = []string{"twin", "memory", "whatsapp", "mood", "calendar", "profile", "routines", "tasklists", "stats", "agent-backups", "skills"}

func Sources(dataDir, memoryDir, configFile string, cloudLayout, models bool) []Source {
	out := []Source{{"sessions/", filepath.Join(dataDir, "sessions")}, {settingsEntry, configFile}}
	for _, name := range RootFiles {
		out = append(out, Source{"data/" + name, filepath.Join(dataDir, name)})
	}
	for _, name := range DataDirectories {
		path := filepath.Join(dataDir, name)
		entry := "data/" + name + "/"
		if name == "memory" {
			path = memoryDir
		}
		if cloudLayout && (name == "memory" || name == "mood") {
			entry = name + "/"
		}
		out = append(out, Source{entry, path})
	}
	if models {
		out = append(out, Source{"data/models/", filepath.Join(dataDir, "models")})
	}
	return out
}
func IsDataEntry(rel string, models bool) bool {
	for _, name := range RootFiles {
		if rel == name {
			return true
		}
	}
	for _, name := range DataDirectories {
		if strings.HasPrefix(rel, name+"/") {
			return true
		}
	}
	return IsImageEntry("data/"+rel) || models && strings.HasPrefix(rel, "models/")
}

// WriteSource skips only absent optional roots. Walk/open/copy errors abort the
// backup rather than producing an apparently successful incomplete archive.
func WriteSource(zw *zip.Writer, s Source) (int, error) {
	return writeSource(zw, s, nil, nil)
}
func writeSource(zw *zip.Writer, s Source, read func(string, string) ([]byte, error), total *int64) (int, error) {
	if s.Path == "" {
		return 0, nil
	}
	fi, err := os.Lstat(s.Path)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	count := 0
	add := func(path, entry string, info os.FileInfo) error {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("backup: symbolic link cannot be archived: %s", path)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("backup: not a regular file: %s", path)
		}
		if total != nil && (info.Size() > MaxFileBytes || *total+info.Size() > MaxTotalBytes) {
			return fmt.Errorf("%w: %s", ErrTooLarge, path)
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(entry)
		header.Method = zip.Deflate
		w, err := zw.CreateHeader(header)
		if err != nil {
			return err
		}
		if read != nil && IsImageEntry(entry) {
			var blob []byte
			blob, err = read(path, entry)
			if err == nil {
				if total != nil && (int64(len(blob)) > MaxFileBytes || *total+int64(len(blob)) > MaxTotalBytes) {
					return fmt.Errorf("%w: %s", ErrTooLarge, path)
				}
				_, err = w.Write(blob)
				if total != nil {
					*total += int64(len(blob))
				}
			}
		} else {
			_, err = io.Copy(w, f)
			if total != nil {
				*total += info.Size()
			}
		}
		if err != nil {
			return err
		}
		count++
		return nil
	}
	if fi.IsDir() {
		err = filepath.Walk(s.Path, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if info.IsDir() {
				return nil
			}
			if strings.HasSuffix(path, ".tmp") || strings.HasSuffix(path, ".synctmp") {
				return nil
			}
			// The undo copy of a folder the agent deleted can hold links. They
			// have no place in an archive, and they must not cost the person
			// every other file of the backup.
			if s.Entry == agentBackupsEntry && !info.Mode().IsRegular() {
				return nil
			}
			rel, err := filepath.Rel(s.Path, path)
			if err != nil {
				return err
			}
			return add(path, strings.TrimSuffix(s.Entry, "/")+"/"+filepath.ToSlash(rel), info)
		})
	} else {
		err = add(s.Path, s.Entry, fi)
	}
	if err != nil {
		return count, fmt.Errorf("backup %s: %w", s.Entry, err)
	}
	return count, nil
}
func Archive(sources []Source) ([]byte, int, error) {
	var buf bytes.Buffer
	count, err := archiveTo(&buf, sources, nil)
	if err != nil {
		return nil, 0, err
	}
	return buf.Bytes(), count, nil
}
func ArchiveImages(sources []Source, dataDir string, portable bool) ([]byte, int, error) {
	var buf bytes.Buffer
	count, err := ArchiveImagesTo(&buf, sources, dataDir, portable)
	if err != nil {
		return nil, 0, err
	}
	return buf.Bytes(), count, nil
}

// withImages adds the picture folders, which Sources leaves to the caller.
func withImages(sources []Source, dataDir string) []Source {
	out := append([]Source(nil), sources...)
	for _, dir := range []string{"images", "generated-images"} {
		out = append(out, Source{"data/" + dir + "/", filepath.Join(dataDir, dir)})
	}
	return out
}

// ArchiveImagesTo is ArchiveImages written straight to w, for a caller that has
// a file to put it in and need not hold the whole archive in memory.
func ArchiveImagesTo(w io.Writer, sources []Source, dataDir string, portable bool) (int, error) {
	return archiveTo(w, withImages(sources, dataDir), func(path, entry string) ([]byte, error) {
		v, err := imgvault.Default()
		if err != nil {
			return nil, err
		}
		plain, err := v.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if portable {
			return plain, nil
		}
		return v.SealData(plain)
	})
}
func archiveTo(w io.Writer, sources []Source, read func(string, string) ([]byte, error)) (int, error) {
	zw := zip.NewWriter(w)
	count := 0
	var total int64
	for _, s := range sources {
		if tooLargeUndo(s) {
			continue
		}
		n, err := writeSource(zw, s, read, &total)
		if err != nil {
			zw.Close()
			return 0, err
		}
		count += n
	}
	if err := zw.Close(); err != nil {
		return 0, err
	}
	return count, nil
}

// Fingerprint sums up what an archive of sources (pictures included) would be
// made of, from names, sizes and change times only: the same value twice means
// that nothing was written in between. size is what the files hold together.
func Fingerprint(sources []Source, dataDir string) (sum string, size int64, err error) {
	h := sha256.New()
	for _, s := range withImages(sources, dataDir) {
		if s.Path == "" || tooLargeUndo(s) {
			continue
		}
		err := filepath.Walk(s.Path, func(path string, info os.FileInfo, err error) error {
			if os.IsNotExist(err) {
				return nil // an optional file, or one deleted just now
			}
			if err != nil {
				return err
			}
			// SQLite rewrites its -shm file by merely opening the database.
			if info.IsDir() || strings.HasSuffix(path, ".tmp") || strings.HasSuffix(path, "-shm") {
				return nil
			}
			fmt.Fprintf(h, "%s|%s|%d|%d\n", s.Entry, path, info.Size(), info.ModTime().UnixNano())
			size += info.Size()
			return nil
		})
		if err != nil {
			return "", 0, err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), size, nil
}

// Pictures are portable only inside an encrypted archive. The source master
// key never enters an archive; destination pictures are sealed before staging.
func IsImageEntry(name string) bool {
	return strings.HasPrefix(name, "data/images/") || strings.HasPrefix(name, "data/generated-images/")
}

// RestoreContent is what a restore writes for one entry of a backup. target is
// the file it is about to replace.
func RestoreContent(name string, blob []byte, dataDir, target string) ([]byte, error) {
	if path.Clean(name) == settingsEntry {
		return keepNetworkClosed(blob, target), nil
	}
	if IsImageEntry(name) {
		v, err := imgvault.Default()
		if err != nil {
			return nil, err
		}
		plain, err := v.OpenData(blob)
		if err != nil {
			return nil, apierr.Newf(apierr.BackupOtherComputer, "restore image: use a password-protected portable backup: %w", err)
		}
		return v.SealData(plain)
	}
	if strings.HasPrefix(name, "sessions/") && strings.HasSuffix(name, ".json") {
		var doc any
		if err := json.Unmarshal(blob, &doc); err != nil {
			return blob, nil
		}
		var walk func(any)
		walk = func(value any) {
			switch x := value.(type) {
			case map[string]any:
				for key, v := range x {
					if key == "image_path" {
						if path, ok := v.(string); ok {
							norm := strings.ReplaceAll(path, "\\", "/")
							for _, dir := range []string{"images", "generated-images"} {
								marker := "/" + dir + "/"
								if i := strings.LastIndex(norm, marker); i >= 0 {
									rel := norm[i+1:]
									clean := filepath.Clean(filepath.FromSlash(rel))
									if !strings.Contains(clean, "..") && !filepath.IsAbs(clean) {
										x[key] = filepath.Join(dataDir, clean)
									}
									break
								}
							}
						}
					} else {
						walk(v)
					}
				}
			case []any:
				for _, v := range x {
					walk(v)
				}
			}
		}
		walk(doc)
		return json.Marshal(doc)
	}
	return blob, nil
}

// closedNetwork names what opens Memo to other devices in the section
// remote_access of the settings, with the value that keeps it closed.
var closedNetwork = map[string]string{"enabled": "false", "keep_open": "false", "ngrok_mode": "false", "tunnel_mode": "lan"}

// keepNetworkClosed takes remote access out of the settings of a backup, except
// for what is switched on in the settings they replace as well. Who reaches Memo
// is decided on the computer it runs on: a backup restored on another one, or
// after remote access was turned off, must not open it at the next start, nor
// switch the sign-in off for a network that stays open.
func keepNetworkClosed(blob []byte, target string) []byte {
	var doc, current yaml.Node
	if err := yaml.Unmarshal(blob, &doc); err != nil {
		return blob // not settings Memo could read
	}
	if b, err := os.ReadFile(target); err == nil {
		_ = yaml.Unmarshal(b, &current) // unreadable: nothing counts as switched on
	}
	now, restored, changed := remoteAccessValues(&current), remoteAccessValues(&doc), false
	for key, value := range restored {
		closed, opens := closedNetwork[key]
		if !opens || value.Value == closed || (now[key] != nil && now[key].Value == value.Value) {
			continue
		}
		*value = yaml.Node{Kind: yaml.ScalarNode, Value: closed}
		changed = true
	}
	has := func(values map[string]*yaml.Node, key, value string) bool {
		return values[key] != nil && values[key].Value == value
	}
	if has(restored, "keep_open", "true") && has(restored, "auth_mode", "none") && now["auth_mode"] != nil && !has(now, "auth_mode", "none") {
		*restored["auth_mode"] = yaml.Node{Kind: yaml.ScalarNode, Value: now["auth_mode"].Value}
		changed = true
	}
	if !changed {
		return blob
	}
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return blob
	}
	return out
}

// remoteAccessValues returns the values in the section remote_access by name.
func remoteAccessValues(settings *yaml.Node) map[string]*yaml.Node {
	section := func(m *yaml.Node) map[string]*yaml.Node {
		values := map[string]*yaml.Node{}
		if m != nil && m.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(m.Content); i += 2 {
				values[m.Content[i].Value] = m.Content[i+1]
			}
		}
		return values
	}
	if len(settings.Content) == 0 {
		return nil
	}
	return section(section(settings.Content[0])["remote_access"])
}
