// Package remoteconfig 负责 Nacos 整份业务配置的选择、校验与运行期刷新。
package remoteconfig

import (
	"context"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	configPath  = "/v2/cs/config"
	listenPath  = "/v1/cs/configs/listener"
	maxResponse = 8 << 20
)

// 读配置时只允许明确缺失和暂时不可用触发本地回退。错误中不能带鉴权 URL 或配置正文。
var (
	ErrMissing     = errors.New("Nacos 配置不存在")
	ErrUnavailable = errors.New("Nacos 暂不可用")
	ErrDenied      = errors.New("Nacos 认证或权限不足")
	ErrResponse    = errors.New("Nacos 响应异常")
)

// nacosSource 每个进程只读取自己的 Data ID，令牌和监听摘要由同一个刷新协程维护。
type nacosSource struct {
	client   *http.Client  // 禁止跳转，连接只在本进程内复用。
	base     string        // 含 /nacos 的 HTTP 入口。
	query    url.Values    // 固定的配置定位参数。
	username string        // 配置客户端账号。
	password string        // 由 Secret 引导的登录密码。
	token    string        // 最近一次登录的访问令牌。
	digest   string        // 仅用于 Nacos 监听协议，版本比较使用文档中的 revision。
	timeout  time.Duration // 单次远程读取的时间预算。
}

// fromEnv 仅从引导环境读取配置中心参数，本地开发默认沿用 -conf。
func fromEnv(service string) (*nacosSource, error) {
	switch os.Getenv("VIDEOWEB_CONFIG_MODE") {
	case "", "local":
		return nil, nil
	case "nacos":
	default:
		return nil, errors.New("VIDEOWEB_CONFIG_MODE 无效")
	}
	address := os.Getenv("NACOS_CONFIG_ADDRESS")
	host, port, err := net.SplitHostPort(address)
	n, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || host == "" || portErr != nil || n == 0 || strings.ContainsAny(host, " /?#@\\\r\n\t") {
		return nil, errors.New("NACOS_CONFIG_ADDRESS 须为 host:port")
	}
	timeout, err := time.ParseDuration(os.Getenv("NACOS_CONFIG_TIMEOUT"))
	if err != nil || timeout < time.Millisecond || timeout > time.Minute {
		return nil, errors.New("NACOS_CONFIG_TIMEOUT 无效")
	}
	dataID, group := os.Getenv("NACOS_CONFIG_DATA_ID"), os.Getenv("NACOS_CONFIG_GROUP")
	namespace := os.Getenv("NACOS_CONFIG_NAMESPACE_ID")
	if dataID != service+".yaml" || strings.TrimSpace(group) == "" || namespace == "" || strings.ContainsAny(group+namespace+dataID, "\x01\x02\r\n") {
		return nil, errors.New("Nacos 配置定位参数无效")
	}
	params := url.Values{"dataId": {dataID}, "group": {group}}
	if namespace != "public" {
		params.Set("namespaceId", namespace)
	}
	username, password := os.Getenv("NACOS_USERNAME"), os.Getenv("NACOS_PASSWORD")
	if !credential(username) || !credential(password) {
		return nil, ErrDenied
	}
	return &nacosSource{
		client: &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 1, IdleConnTimeout: time.Minute},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		base: "http://" + address + "/nacos", query: params, username: username, password: password, timeout: timeout,
	}, nil
}

// request 限制响应大小，丢弃原始网络错误，避免 URL 中令牌和异常响应进入业务日志。
func (s *nacosSource) request(ctx context.Context, path string, form url.Values) (int, []byte, error) {
	method := http.MethodGet
	if form != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+path, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, nil, ErrResponse
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if path == configPath {
		req.URL.RawQuery = s.query.Encode()
	}
	if path == listenPath {
		req.Header.Set("Long-Pulling-Timeout", "30000")
	}
	if s.token != "" {
		query := req.URL.Query()
		query.Set("accessToken", s.token)
		req.URL.RawQuery = query.Encode()
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, nil, networkError(err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 401, 403:
		s.token = ""
		return 0, nil, ErrDenied
	case 408, 429, 500, 502, 503, 504:
		return 0, nil, ErrUnavailable
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return 0, nil, networkError(err)
	}
	if len(body) > maxResponse {
		return 0, nil, ErrResponse
	}
	return resp.StatusCode, body, nil
}

// networkError 仅将明确的网络故障与超时归为可回退类别。
func networkError(err error) error {
	var op *net.OpError
	var timeout net.Error
	if errors.As(err, &op) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return ErrUnavailable
	}
	if errors.As(err, &timeout) && timeout.Timeout() {
		return ErrUnavailable
	}
	return ErrResponse
}

// login 首次请求和令牌失效后重新登录。复用进程内令牌，避免为每次轮询登录。
func (s *nacosSource) login(ctx context.Context) error {
	status, data, err := s.request(ctx, "/v1/auth/users/login", url.Values{"username": {s.username}, "password": {s.password}})
	if err != nil {
		return err
	}
	var auth struct {
		Token string `json:"accessToken"`
	}
	if status != 200 || json.Unmarshal(data, &auth) != nil || auth.Token == "" {
		return ErrDenied
	}
	s.token = auth.Token
	return nil
}

// read 直接访问 Nacos 2.5 查询接口，绕开 SDK 的 failover 和磁盘快照。
// 只有服务端的资源缺失码与 HTTP 404 同时出现时才认定该配置不存在。
func (s *nacosSource) read(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	if s.token == "" {
		if err := s.login(ctx); err != nil {
			return nil, err
		}
	}
	status, data, err := s.request(ctx, configPath, nil)
	if err != nil {
		return nil, err
	}
	var result struct {
		Code *int   `json:"code"`
		Data string `json:"data"`
	}
	if json.Unmarshal(data, &result) != nil || result.Code == nil {
		return nil, ErrResponse
	}
	if status == 404 && *result.Code == 20004 {
		s.digest = ""
		return nil, ErrMissing
	}
	if *result.Code == 10001 {
		s.token = ""
		return nil, ErrDenied
	}
	if status != 200 || *result.Code != 0 {
		return nil, ErrResponse
	}
	s.digest = fmt.Sprintf("%x", md5.Sum([]byte(result.Data)))
	return []byte(result.Data), nil
}

// listen 使用 Nacos 2.x HTTP 长轮询。服务器返回变更时只发信号，实际内容始终由 read 核对。
func (s *nacosSource) listen(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second+s.timeout)
	defer cancel()
	probe := s.query.Get("dataId") + "\x02" + s.query.Get("group") + "\x02" + s.digest
	if ns := s.query.Get("namespaceId"); ns != "" {
		probe += "\x02" + ns
	}
	status, _, err := s.request(ctx, listenPath, url.Values{"Listening-Configs": {probe + "\x01"}})
	if err != nil {
		return err
	}
	if status != 200 {
		return ErrResponse
	}
	return nil
}
