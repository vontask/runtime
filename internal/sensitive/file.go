package sensitive

import (
	"bytes"
	"path"
	"regexp"
	"slices"
	"strings"
)

var (
	credentialFolders = []string{
		".ssh", ".gnupg", ".aws", ".azure", ".kube", ".docker", "secrets", ".secrets", "credentials",
	}

	credentialNames = []string{
		".env", ".netrc", "_netrc", ".pgpass", "pgpass.conf", ".htpasswd", ".htdigest", ".pypirc", ".git-credentials",
		".vault-token", ".dockercfg", ".mylogin.cnf", "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "shadow", "passwd",
		"kubeconfig", "rclone.conf", "credentials", "token", "apikey",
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

	wordBreak = regexp.MustCompile(`[^a-z0-9]+`)
)

func namesCredentials(name string) bool {
	lowered := strings.ToLower(name)
	base := path.Base(lowered)

	for folder := range strings.SplitSeq(path.Dir(lowered), "/") {
		if slices.Contains(credentialFolders, folder) {
			return true
		}
	}

	if endsWith(base, exampleEndings) {
		return false
	}

	ending := path.Ext(base)

	if slices.Contains(credentialNames, base) || endsWith(base, credentialEndings) ||
		strings.HasPrefix(base, ".env.") || ending == ".env" {
		return true
	}

	if slices.Contains(proseEndings, ending) || slices.Contains(codeEndings, ending) || ending == ".jar" {
		return false
	}

	words := strings.Fields(wordBreak.ReplaceAllString(strings.TrimSuffix(base, ending), " "))

	for index, word := range words {
		last := index == len(words)-1

		switch word {
		case "credential", "credentials", "secret", "secrets", "passwords", "passwd":
			return true
		case "password", "apikey", "apikeys", "tokens":
			if last {
				return true
			}
		case "service":
			if !last && words[index+1] == "account" && ending == ".json" {
				return true
			}
		}
	}

	return false
}

func endsWith(base string, endings []string) bool {
	return slices.ContainsFunc(endings, func(ending string) bool { return strings.HasSuffix(base, ending) })
}

// holdsCertificates is true for a file in the form of a key that only holds what everybody may know.
func holdsCertificates(content []byte) bool {
	public := bytes.Contains(content, []byte("-----BEGIN CERTIFICATE-----")) ||
		bytes.Contains(content, []byte("-----BEGIN PUBLIC KEY-----"))

	return public && !bytes.Contains(content, []byte("PRIVATE"))
}
