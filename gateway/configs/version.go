package configs

import (
	"fmt"
	"regexp"
	"strings"
)

// PublicAPIVersion 是公共路由、健康响应与能力目录共用的契约主版本。
const PublicAPIVersion = "v1"

var releaseVersionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-((0|[1-9][0-9]*|[0-9]*[a-zA-Z-][0-9a-zA-Z-]*)(\.(0|[1-9][0-9]*|[0-9]*[a-zA-Z-][0-9a-zA-Z-]*))*))?(\+([0-9a-zA-Z-]+(\.[0-9a-zA-Z-]+)*))?$`)

// ValidateReleaseVersion 校验 SemVer 正式版、预发布版与构建元数据。
func ValidateReleaseVersion(version string) error {
	if !releaseVersionPattern.MatchString(version) {
		return fmt.Errorf("发布版本号 %q 不符合 SemVer", version)
	}
	return nil
}

// ReleaseInfo 是发布版本在不同制品中的标准身份。
type ReleaseInfo struct {
	Version    string
	ImageTag   string
	Prerelease bool
}

// DescribeRelease 校验 SemVer 并推导合法 OCI 标签和预发布状态。
func DescribeRelease(version string) (ReleaseInfo, error) {
	if err := ValidateReleaseVersion(version); err != nil {
		return ReleaseInfo{}, err
	}
	imageTag := strings.ReplaceAll(version, "+", "_")
	if len(imageTag) > 128 {
		return ReleaseInfo{}, fmt.Errorf("发布版本 %q 推导的 OCI 标签超过 128 字节", version)
	}
	withoutMetadata, _, _ := strings.Cut(version, "+")
	_, _, prerelease := strings.Cut(withoutMetadata, "-")
	return ReleaseInfo{Version: version, ImageTag: imageTag, Prerelease: prerelease}, nil
}
