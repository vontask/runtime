package deploy

import "io/fs"

const unblocked = 0

func readTenant(fs.FileInfo) tenant {
	return tenant{user: -1, group: -1}
}
