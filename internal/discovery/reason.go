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
	credentialFolders = []string{
		".ssh", ".gnupg", ".aws", ".azure", ".kube", ".docker", "secrets", ".secrets", "credentials",
	}

	credentialNames = []string{
		".env", ".netrc", "_netrc", ".pgpass", "pgpass.conf", ".htpasswd", ".htdigest", ".pypirc", ".git-credentials",
		".vault-token", ".dockercfg", ".my.cnf", ".mylogin.cnf", "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519",
		"shadow", "passwd", "kubeconfig", "wp-config.php", "rclone.conf", "credentials", "token", "apikey",
	}

	credentialEndings = []string{
		".pem", ".key", ".p12", ".pfx", ".jks", ".keystore", ".ppk", ".kdbx", ".gpg", ".pgp", ".tfstate", ".tfvars",
		".ovpn", ".secret", ".token", ".age",
	}

	// exampleEndings mark a copy that shows which settings exist. Its content is still examined.
	exampleEndings = []string{".example", ".sample", ".template", ".dist", ".default"}

	// proseEndings and codeEndings belong to files whose names mention credentials without holding any.
	proseEndings = []string{".html", ".htm", ".css", ".scss", ".md", ".rst", ".svg", ".ftl", ".hbs", ".ejs", ".vm"}

	codeEndings = []string{
		".js", ".mjs", ".cjs", ".ts", ".tsx", ".jsx", ".py", ".lua", ".java", ".kt", ".go", ".rb", ".php", ".cs", ".c",
		".h", ".cpp", ".rs", ".sk", ".groovy", ".pl",
	}

	databaseEndings = []string{
		".db", ".db3", ".sqlite", ".sqlite3", ".mdb", ".accdb", ".ldb", ".sst", ".frm", ".ibd", ".myd", ".myi", ".rdb",
		".aof", ".sql", ".dump", ".mca", ".mcr", ".dbf", ".fdb", ".realm", ".wal", ".db-wal", ".db-shm", ".db-journal",
		".sqlite-wal", ".sqlite-shm", ".sqlite-journal", ".sqlite3-wal", ".sqlite3-shm", ".sqlite3-journal",
	}

	sessionNames = []string{"session.lock", "session.json", "sessions.json", "cookies", "cookies.txt", "cookies.json"}

	sessionEndings = []string{".session", ".sid", ".pid", ".lock", ".cookie", ".cookies"}

	logFolders = []string{"logs", "log", "crash-reports"}

	logName = regexp.MustCompile(`(?i)(\.log([.\-_]\d[\d.\-_]*)?|\.log\.[\w\-]+|\.out|\.err)(\.(gz|xz|zst|bz2|zip))?$`)

	wordBreak = regexp.MustCompile(`[^a-z0-9]+`)
)

// JudgeName examines only the path. A file that it holds back as credentials need not be read at all.
func JudgeName(name string) Reason {
	lowered := strings.ToLower(name)
	base := path.Base(lowered)
	folders := strings.Split(path.Dir(lowered), "/")

	switch {
	case namesCredentials(base, folders):
		return Credentials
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

func namesCredentials(base string, folders []string) bool {
	if slices.ContainsFunc(folders, func(folder string) bool { return slices.Contains(credentialFolders, folder) }) {
		return true
	}

	if endsWith(base, exampleEndings) {
		return false
	}

	if slices.Contains(credentialNames, base) || endsWith(base, credentialEndings) || strings.HasPrefix(base, ".env.") {
		return true
	}

	ending := path.Ext(base)

	if ending == ".env" {
		return true
	}

	if slices.Contains(proseEndings, ending) || slices.Contains(codeEndings, ending) || ending == ".jar" {
		return false
	}

	words := strings.Fields(wordBreak.ReplaceAllString(strings.TrimSuffix(base, ending), " "))

	for index, word := range words {
		switch word {
		case "credential", "credentials", "secret", "secrets", "passwords", "passwd":
			return true
		case "password", "apikey", "apikeys", "tokens":
			if index == len(words)-1 {
				return true
			}
		case "service":
			if index+1 < len(words) && words[index+1] == "account" && ending == ".json" {
				return true
			}
		}
	}

	return false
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

// Judge examines a file completely. Content beyond the limit counts as too large whatever it holds.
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

	if holdsCredentials(name, string(content)) {
		return Credentials
	}

	return ""
}
