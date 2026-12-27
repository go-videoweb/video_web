package remoteconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"gopkg.in/yaml.v3"
)

var (
	ErrDocument = errors.New("配置文档格式、结构或字段类型无效")
	ErrRevision = errors.New("配置 revision 低于已接收的有效版本")
)

// document 与单节点初始化 Job 发布的 YAML 信封一致，指针用于区分缺失和显式版本零。
type document struct {
	Schema   int            `yaml:"schema_version"` // 配置结构版本。
	Revision *uint64        `yaml:"revision"`       // 当前 Data ID 的发布序号。
	Config   map[string]any `yaml:"config"`         // 每次发布的完整业务配置。
}

// decode 将一份完整 YAML 解码到新对象。解析器的错误可能包含密码，禁止透传。
func decode(raw []byte, target proto.Message) (uint64, error) {
	var doc document
	reader := yaml.NewDecoder(bytes.NewReader(raw))
	reader.KnownFields(true)
	if reader.Decode(&doc) != nil || doc.Revision == nil {
		return 0, ErrDocument
	}
	revision := *doc.Revision
	if doc.Schema != 1 || len(doc.Config) == 0 || reader.Decode(new(any)) != io.EOF {
		return revision, ErrDocument
	}
	// protojson 同时检查未知字段、同一字段的两种拼写以及 Duration 等特殊类型。
	payload, err := json.Marshal(doc.Config)
	if err != nil || protojson.Unmarshal(payload, target) != nil {
		return revision, ErrDocument
	}
	return revision, nil
}

// revisionOf 只读取并校验文档外壳，用于在完整业务字段校验前执行版本门禁。
func revisionOf(raw []byte) (uint64, error) {
	var doc document
	reader := yaml.NewDecoder(bytes.NewReader(raw))
	reader.KnownFields(true)
	if reader.Decode(&doc) != nil || doc.Revision == nil {
		return 0, ErrDocument
	}
	if doc.Schema != 1 || len(doc.Config) == 0 || reader.Decode(new(any)) != io.EOF {
		return *doc.Revision, ErrDocument
	}
	return *doc.Revision, nil
}

// credential 拒绝未填的模板值，避免把示例账号当成可用凭据。
func credential(s string) bool {
	return strings.TrimSpace(s) != "" && !strings.HasPrefix(s, "CHANGE_ME_")
}

// Required 检查服务必填值，错误仅包含代码中定义的字段名。
func Required(field, value string) error {
	if !credential(value) {
		return fmt.Errorf("配置字段缺失或仍为占位符: %s", field)
	}
	return nil
}

// Address 校验服务监听地址或依赖地址，拒绝 URL、空主机和非法端口。
func Address(field, address string) error {
	host, port, err := net.SplitHostPort(address)
	if err == nil && host != "" && !strings.ContainsAny(host, " /?#@\\\r\n\t") && validPort(port) {
		return nil
	}
	return fmt.Errorf("地址无效: %s", field)
}

// validPort 检查 TCP 端口是否在允许范围内。
func validPort(port string) bool {
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n > 0
}

// Redis 校验集群节点、端口和密码。
func Redis(host string, ports []string, password string) error {
	if len(ports) == 0 || !credential(host) || !credential(password) {
		return errors.New("data.redis_cluster 配置不完整")
	}
	for _, port := range ports {
		if err := Address("data.redis_cluster.port", net.JoinHostPort(host, port)); err != nil {
			return err
		}
	}
	return nil
}

// MySQL 校验连接信息和连接池上限，零值沿用业务默认值。
func MySQL(host, port, user, password, database string, idle, open int32) error {
	if err := Address("data.mysql", net.JoinHostPort(host, port)); err != nil {
		return err
	}
	if !credential(user) || !credential(password) || !credential(database) {
		return errors.New("data.mysql 凭据或数据库名无效")
	}
	if idle < 0 || open < 0 || (open > 0 && idle > open) {
		return errors.New("data.mysql 连接池大小无效")
	}
	return nil
}

// Rabbit 校验生产端及消费端共用的 RabbitMQ 配置。
func Rabbit(host, port, user, password, vhost string) error {
	if err := Address("rabbit", net.JoinHostPort(host, port)); err != nil {
		return err
	}
	if !credential(user) || !credential(password) || !credential(vhost) {
		return errors.New("RabbitMQ 凭据或 vhost 无效")
	}
	return nil
}

// Registry 校验四个进程共同使用的注册中心配置。
func Registry(address, group, username, password string) error {
	if err := Address("registry.nacos.address", address); err != nil {
		return err
	}
	if !credential(group) || !credential(username) || !credential(password) {
		return errors.New("registry.nacos 分组或凭据无效")
	}
	return nil
}
