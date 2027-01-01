// Package discovery decides which unmanaged files may be collected. The agent asks before it sends anything, and the
// control plane asks again before it stores or imports what an agent sent.
package discovery

import (
	"bytes"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	// ContentLimit is the size of the largest file whose text is collected.
	ContentLimit = 64 << 10

	// RowLimit bounds the files of one inventory.
	RowLimit = 5000
)

// Reason says why the content of a file is not collected. It is empty when nothing speaks against that.
type Reason string

const (
	Binary Reason = "binary"

	TooLarge Reason = "too_large"

	// Credentials means that the file consists of credentials, or that one in it cannot be separated from the text.
	Credentials Reason = "credentials"

	Log Reason = "log"

	Database Reason = "database"

	Session Reason = "session"

	// World marks a folder that holds a game world. It is one entry, and nothing in it is examined.
	World Reason = "world"

	// Off means that no policy asks for content.
	Off Reason = "off"
)

// Reasons lists every reason.
func Reasons() []Reason {
	return []Reason{Binary, TooLarge, Credentials, Log, Database, Session, World, Off}
}

// WorldFile is the name of the file that makes a folder a game world.
const WorldFile = "level.dat"

// Limits name what kept a search from being complete.
const (
	LimitFiles = "files"

	LimitFolders = "folders"

	LimitDepth = "depth"

	LimitTime = "time"

	LimitBytes = "bytes"

	// LimitUnreadable means that a folder could not be opened.
	LimitUnreadable = "unreadable"

	// LimitContent means that every file is listed, but the text of some was left out.
	LimitContent = "content"

	// LimitStored means that the control plane keeps no more files for the instance.
	LimitStored = "stored"
)

var (
	// databaseEndings belong to the files in which a database stores its data. Settings and statements are ordinary
	// text.
	databaseEndings = []string{
		".db", ".db3", ".sqlite", ".sqlite3", ".mdb", ".accdb", ".ldb", ".sst", ".frm", ".ibd", ".myd", ".myi", ".rdb",
		".aof", ".dump", ".mca", ".mcr", ".dbf", ".fdb", ".realm", ".wal", ".db-wal", ".db-shm", ".db-journal",
		".sqlite-wal", ".sqlite-shm", ".sqlite-journal", ".sqlite3-wal", ".sqlite3-shm", ".sqlite3-journal",
	}

	sessionNames = []string{"session.lock", "session.json", "sessions.json", "cookies", "cookies.txt", "cookies.json"}

	sessionEndings = []string{".session", ".sid", ".pid", ".cookie", ".cookies"}

	logFolders = []string{"logs", "log", "crash-reports"}

	logName = regexp.MustCompile(`(?i)(\.log([.\-_]\d[\d.\-_]*)?|\.log\.[\w\-]+|\.out|\.err)(\.(gz|xz|zst|bz2|zip))?$`)

	// settingEndings belong to configuration, which stays eligible in a folder whose name suggests something else.
	settingEndings = []string{".yml", ".yaml", ".toml", ".properties", ".conf", ".cfg", ".ini", ".xml"}
)

// JudgeName examines only the path. It recognises state, and leaves credentials to package sensitive.
func JudgeName(name string) Reason {
	lowered := strings.ToLower(name)
	base := path.Base(lowered)

	var folders []string

	if !endsWith(base, settingEndings) {
		folders = strings.Split(path.Dir(lowered), "/")
	}

	switch {
	case slices.Contains(sessionNames, base), strings.HasPrefix(base, "sess_"), endsWith(base, sessionEndings),
		slices.Contains(folders, "sessions"), slices.Contains(folders, "session"):
		return Session
	case endsWith(base, databaseEndings), slices.Contains(folders, "leveldb"):
		return Database
	case logName.MatchString(base), slices.ContainsFunc(folders, func(folder string) bool {
		return slices.Contains(logFolders, folder)
	}):
		return Log
	default:
		return ""
	}
}

func endsWith(base string, endings []string) bool {
	return slices.ContainsFunc(endings, func(ending string) bool { return strings.HasSuffix(base, ending) })
}

// JudgeHead recognises binary content by how it begins.
func JudgeHead(head []byte) Reason {
	switch {
	case bytes.HasPrefix(head, []byte("SQLite format 3\x00")):
		return Database
	case bytes.IndexByte(head, 0) >= 0:
		return Binary
	default:
		return ""
	}
}

// Judge examines everything about a file but the credentials in it. Content beyond the limit counts as too large,
// whatever it holds.
func Judge(name string, content []byte) Reason {
	if reason := JudgeName(name); reason != "" {
		return reason
	}

	if reason := JudgeHead(content); reason != "" {
		return reason
	}

	if len(content) > ContentLimit {
		return TooLarge
	}

	if !utf8.Valid(content) {
		return Binary
	}

	return ""
}
