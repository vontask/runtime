package settings

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/vontask/runtime/internal/asset"
)

const (
	assetLimit = 20 << 30

	assetCeiling = 500 << 30
)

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

		if err != nil || limit < 1 || limit > assetCeiling {
			problems = append(problems, fmt.Errorf(
				"RUNTIME_ASSET_LIMIT_BYTES must be a number from 1 to %d", int64(assetCeiling),
			))
		}

		assets.Limit = limit
	}

	bucket := lookup(prefix + "BUCKET")

	if bucket == "" {
		return assets, problems
	}

	if assets.Directory != "" {
		problems = append(problems, errors.New("set RUNTIME_ASSET_DIRECTORY or RUNTIME_ASSET_S3_BUCKET, not both"))
	}

	remote := &asset.Access{
		Bucket:     bucket,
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
	assets.Remote = remote

	return assets, problems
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
