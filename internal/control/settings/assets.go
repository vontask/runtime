package settings

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/vontask/runtime/internal/asset"
)

const assetLimit = 20 << 30

// Assets selects where asset content is stored. At most one of Directory and Remote is set.
type Assets struct {
	Directory string

	Remote *asset.Access

	// Limit bounds one asset in bytes.
	Limit int64
}

func loadAssets(lookup func(string) string) (Assets, []error) {
	const prefix = "RUNTIME_ASSET_S3_"

	assets := Assets{Directory: lookup("RUNTIME_ASSET_DIRECTORY"), Limit: assetLimit}

	var problems []error

	if value := lookup("RUNTIME_ASSET_LIMIT_BYTES"); value != "" {
		limit, err := strconv.ParseInt(value, 10, 64)

		if err != nil || limit < 1 {
			problems = append(problems, errors.New("RUNTIME_ASSET_LIMIT_BYTES must be a positive number"))
		}

		assets.Limit = limit
	}

	if lookup(prefix+"BUCKET") == "" {
		return assets, problems
	}

	if assets.Directory != "" {
		problems = append(problems, errors.New("set RUNTIME_ASSET_DIRECTORY or RUNTIME_ASSET_S3_BUCKET, not both"))
	}

	remote, failures := loadAccess(lookup, prefix)
	assets.Remote = remote

	return assets, append(problems, failures...)
}

// loadAccess reads the access to a bucket from the variables with a prefix.
func loadAccess(lookup func(string) string, prefix string) (*asset.Access, []error) {
	var problems []error

	remote := &asset.Access{
		Bucket:     lookup(prefix + "BUCKET"),
		Endpoint:   lookup(prefix + "ENDPOINT"),
		Public:     lookup(prefix + "PUBLIC_ENDPOINT"),
		Region:     lookup(prefix + "REGION"),
		Prefix:     strings.Trim(lookup(prefix+"PREFIX"), "/"),
		Identifier: lookup(prefix + "ACCESS_KEY_ID"),
	}

	if remote.Region == "" {
		remote.Region = "us-east-1"
	}

	for name, address := range map[string]string{"ENDPOINT": remote.Endpoint, "PUBLIC_ENDPOINT": remote.Public} {
		if address != "" && !isAddress(address) {
			problems = append(problems, fmt.Errorf("%s must be an http or https address", prefix+name))
		}
	}

	if namesBucket(remote.Endpoint, remote.Bucket) || namesBucket(remote.Public, remote.Bucket) {
		problems = append(problems, fmt.Errorf("%sENDPOINT must not end with the name of the bucket", prefix))
	}

	if value := lookup(prefix + "PATH_STYLE"); value != "" {
		path, err := strconv.ParseBool(value)

		if err != nil {
			problems = append(problems, fmt.Errorf("%sPATH_STYLE must be true or false", prefix))
		}

		remote.Path = path
	}

	if remote.Identifier == "" {
		problems = append(problems, fmt.Errorf("%sACCESS_KEY_ID is required", prefix))
	}

	remote.File = lookup(prefix + "SECRET_KEY_FILE")

	secret, err := asset.ReadSecret(remote.File)

	if err != nil {
		problems = append(problems, fmt.Errorf("%sSECRET_KEY_FILE: %w", prefix, err))
	}

	remote.Secret = secret

	return remote, problems
}

func isAddress(address string) bool {
	parsed, err := url.Parse(address)

	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" &&
		parsed.User == nil && parsed.RawQuery == ""
}

// namesBucket recognises an address copied from a console that shows it together with the bucket.
func namesBucket(address string, bucket string) bool {
	parsed, err := url.Parse(address)

	return err == nil && bucket != "" && strings.HasSuffix(strings.TrimRight(parsed.Path, "/"), "/"+bucket)
}
