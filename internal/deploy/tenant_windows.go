package deploy

import "io/fs"

func readTenant(fs.FileInfo) tenant {
	return tenant{user: -1, group: -1}
}
