// Package update 提供 GitHub Releases 最新版本检测与语义化版本比较。
//
// 本包只负责网络查询与纯逻辑比较，不依赖 UI，便于单独测试。
package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// DefaultRepo 是本项目的 GitHub 仓库（owner/repo）。
const DefaultRepo = "liper/thinkbook-tools"

// ErrNoRelease 表示仓库尚无任何已发布的正式 Release。
var ErrNoRelease = errors.New("no published release")

// Release 描述 GitHub 上一个已发布版本的关键信息。
type Release struct {
	Tag         string `json:"tag_name"`
	URL         string `json:"html_url"`
	Name        string `json:"name"`
	PublishedAt string `json:"published_at"`
}

// FetchLatest 查询指定仓库的最新正式 Release（GitHub latest 接口自动排除草稿与预发布）。
func FetchLatest(ctx context.Context, repo string, client *http.Client) (Release, error) {
	if repo == "" {
		repo = DefaultRepo
	}
	owner, name, ok := splitRepo(repo)
	if !ok {
		return Release{}, fmt.Errorf("非法仓库名: %q", repo)
	}
	endpoint := fmt.Sprintf("https://api.github.com/repos/%s/%s/releases/latest", owner, name)
	return fetchLatest(ctx, client, endpoint, repo)
}

func splitRepo(repo string) (owner, name string, ok bool) {
	parts := strings.Split(repo, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	if strings.ContainsAny(repo, " \t\r\n?#") {
		return "", "", false
	}
	return parts[0], parts[1], true
}

func fetchLatest(ctx context.Context, client *http.Client, endpoint, repo string) (Release, error) {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Release{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "ThinkBookTools")

	resp, err := client.Do(req)
	if err != nil {
		return Release{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return Release{}, ErrNoRelease
	}
	if resp.StatusCode != http.StatusOK {
		return Release{}, fmt.Errorf("GitHub API 返回 %s", resp.Status)
	}

	var rel Release
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel); err != nil {
		return Release{}, fmt.Errorf("解析 GitHub Release 失败: %w", err)
	}
	if strings.TrimSpace(rel.Tag) == "" {
		return Release{}, errors.New("GitHub Release 缺少 tag_name")
	}
	if rel.URL == "" {
		rel.URL = fmt.Sprintf("https://github.com/%s/releases/tag/%s", repo, rel.Tag)
	}
	return rel, nil
}

type version struct {
	nums []uint64
	pre  string
}

// CompareVersions 比较两个版本字符串，返回 -1/0/1；任一版本无法解析时 ok=false。
// 支持 v 前缀、数字点分核心版本、`-beta.1` 预发布后缀，以及旧式 `v1.8.2.beta` 后缀。
func CompareVersions(a, b string) (int, bool) {
	va, okA := parseVersion(a)
	vb, okB := parseVersion(b)
	if !okA || !okB {
		return 0, false
	}
	return compareParsed(va, vb), true
}

// IsNewer 判断 latest 是否比 current 更新；无法解析时保守返回 false。
func IsNewer(current, latest string) bool {
	cmp, ok := CompareVersions(current, latest)
	return ok && cmp < 0
}

func parseVersion(s string) (version, bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i] // 忽略 build metadata
	}
	pre := ""
	if i := strings.IndexByte(s, '-'); i >= 0 {
		pre = s[i+1:]
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	var nums []uint64
	for i, p := range parts {
		if p == "" {
			return version{}, false
		}
		n, err := strconv.ParseUint(p, 10, 64)
		if err != nil {
			if i == 0 {
				return version{}, false
			}
			// 兼容 v1.8.2.beta 这类非标准预发布后缀
			if pre == "" {
				pre = strings.Join(parts[i:], ".")
			}
			break
		}
		nums = append(nums, n)
	}
	if len(nums) == 0 {
		return version{}, false
	}
	return version{nums: nums, pre: pre}, true
}

func compareParsed(a, b version) int {
	n := len(a.nums)
	if len(b.nums) > n {
		n = len(b.nums)
	}
	for i := 0; i < n; i++ {
		var av, bv uint64
		if i < len(a.nums) {
			av = a.nums[i]
		}
		if i < len(b.nums) {
			bv = b.nums[i]
		}
		if av < bv {
			return -1
		}
		if av > bv {
			return 1
		}
	}
	if a.pre == "" && b.pre == "" {
		return 0
	}
	if a.pre == "" {
		return 1 // 正式版高于预发布版
	}
	if b.pre == "" {
		return -1
	}
	return comparePreRelease(a.pre, b.pre)
}

func comparePreRelease(a, b string) int {
	as := strings.Split(a, ".")
	bs := strings.Split(b, ".")
	n := len(as)
	if len(bs) < n {
		n = len(bs)
	}
	for i := 0; i < n; i++ {
		an, aerr := strconv.ParseUint(as[i], 10, 64)
		bn, berr := strconv.ParseUint(bs[i], 10, 64)
		switch {
		case aerr == nil && berr == nil:
			if an < bn {
				return -1
			}
			if an > bn {
				return 1
			}
		case aerr == nil:
			return -1 // 数字标识符优先级低于字母标识符
		case berr == nil:
			return 1
		default:
			if as[i] < bs[i] {
				return -1
			}
			if as[i] > bs[i] {
				return 1
			}
		}
	}
	if len(as) < len(bs) {
		return -1
	}
	if len(as) > len(bs) {
		return 1
	}
	return 0
}
