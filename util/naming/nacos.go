package naming

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-kratos/kratos/v2/registry"
	"github.com/nacos-group/nacos-sdk-go/v2/clients"
	"github.com/nacos-group/nacos-sdk-go/v2/common/constant"
	"github.com/nacos-group/nacos-sdk-go/v2/model"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
)

const endpointsMetadata = "videoweb.endpoints"

// namingClient 声明注册、发现和订阅所需的 Nacos SDK 接口。
type namingClient interface {
	RegisterInstance(vo.RegisterInstanceParam) (bool, error)
	DeregisterInstance(vo.DeregisterInstanceParam) (bool, error)
	GetService(vo.GetServiceParam) (model.Service, error)
	Subscribe(*vo.SubscribeParam) error
	Unsubscribe(*vo.SubscribeParam) error
}

// Config 描述从本地配置读取的 Nacos 地址、分组、认证信息和请求超时。
type Config struct {
	Address     string        // Nacos 客户端连接地址，使用 host:port 格式。
	NamespaceID string        // 注册与发现所属的 Nacos 命名空间 ID。
	Group       string        // 服务分组，留空时使用 Nacos 默认分组。
	Username    string        // 客户端认证用户名，可与 Password 一起留空。
	Password    string        // 与 Username 配对的认证密码。
	Timeout     time.Duration // SDK 请求超时，零值使用 5 秒。
}

// Registry 在同一个 Nacos 客户端上提供 Kratos 注册和发现。
type Registry struct {
	client        namingClient             // 负责与 Nacos 通信的客户端。
	group         string                   // 注册、查询和订阅共用的分组。
	mu            sync.Mutex               // 保护订阅映射及共享订阅的创建和移除。
	subscriptions map[string]*subscription // 按服务名索引进程内的共享订阅。
}

var (
	_ registry.Registrar = (*Registry)(nil)
	_ registry.Discovery = (*Registry)(nil)
)

// New 创建 Naming 客户端。服务注销和 RPC 连接关闭后应执行返回的清理函数。
func New(cfg Config) (*Registry, func(), error) {
	host, port, err := splitAddress(cfg.Address)
	if err != nil {
		return nil, nil, fmt.Errorf("Nacos 地址无效: %w", err)
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 5 * time.Second
	}
	if cfg.Timeout < time.Millisecond {
		return nil, nil, errors.New("Nacos 超时至少为 1ms")
	}
	if (cfg.Username == "") != (cfg.Password == "") {
		return nil, nil, errors.New("Nacos 用户名和密码须同时配置")
	}
	group := strings.TrimSpace(cfg.Group)
	if group == "" {
		group = constant.DEFAULT_GROUP
	}
	// 各进程使用独立临时目录，避免沿用其他进程的实例缓存。
	workdir, err := os.MkdirTemp("", "videoweb-nacos-")
	if err != nil {
		return nil, nil, fmt.Errorf("创建 Nacos SDK 临时目录: %w", err)
	}
	client, err := clients.NewNamingClient(vo.NacosClientParam{
		ClientConfig: constant.NewClientConfig(
			constant.WithNamespaceId(cfg.NamespaceID),
			constant.WithUsername(cfg.Username),
			constant.WithPassword(cfg.Password),
			constant.WithTimeoutMs(uint64(cfg.Timeout.Milliseconds())),
			constant.WithNotLoadCacheAtStart(true),
			constant.WithUpdateCacheWhenEmpty(true),
			constant.WithLogLevel("warn"),
			constant.WithLogDir(filepath.Join(workdir, "log")),
			constant.WithCacheDir(filepath.Join(workdir, "cache")),
		),
		ServerConfigs: []constant.ServerConfig{*constant.NewServerConfig(host, port)},
	})
	if err != nil {
		_ = os.RemoveAll(workdir)
		return nil, nil, errors.New("创建 Nacos Naming 客户端失败，请检查地址、网络和认证配置")
	}
	return &Registry{client: client, group: group, subscriptions: make(map[string]*subscription)}, sync.OnceFunc(func() {
		client.CloseClient()
		_ = os.RemoveAll(workdir)
	}), nil
}

// splitAddress 解析 host:port，并将端口限制在 1 到 65535。
func splitAddress(address string) (string, uint64, error) {
	host, rawPort, err := net.SplitHostPort(address)
	if err != nil || host == "" || strings.ContainsAny(host, "/\\?#@ \t\r\n") {
		return "", 0, errors.New("需要 host:port 格式")
	}
	port, err := strconv.ParseUint(rawPort, 10, 16)
	if err != nil || port == 0 {
		return "", 0, errors.New("端口须在 1 到 65535 之间")
	}
	return host, port, nil
}

// instanceParam 生成一条 Nacos 实例记录，将多个监听端点放入同一份元数据。
func (r *Registry) instanceParam(service *registry.ServiceInstance) (vo.RegisterInstanceParam, error) {
	if service == nil || strings.TrimSpace(service.Name) == "" || len(service.Endpoints) == 0 {
		return vo.RegisterInstanceParam{}, errors.New("Nacos 注册需要服务名和至少一个 endpoint")
	}
	param := vo.RegisterInstanceParam{
		ServiceName: service.Name, GroupName: r.group, Weight: 1,
		Enable: true, Healthy: true, Ephemeral: true,
	}
	// SDK 重连按服务名恢复一条注册记录，多个监听端口随同一实例的元数据发布。
	for _, endpoint := range service.Endpoints {
		u, err := url.Parse(endpoint)
		if err != nil || u.Scheme == "" || u.User != nil || u.Path != "" || u.Fragment != "" {
			return vo.RegisterInstanceParam{}, fmt.Errorf("服务 %s 的 endpoint 必须包含协议和 host:port", service.Name)
		}
		host, port, err := splitAddress(u.Host)
		if err != nil {
			return vo.RegisterInstanceParam{}, fmt.Errorf("服务 %s 的 endpoint 无效: %w", service.Name, err)
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
			return vo.RegisterInstanceParam{}, fmt.Errorf("服务 %s 须发布实际监听地址", service.Name)
		}
		if param.Port == 0 || u.Scheme == "grpc" || u.Scheme == "grpcs" {
			param.Ip, param.Port = host, port
		}
	}
	endpoints, err := json.Marshal(service.Endpoints)
	if err != nil {
		return vo.RegisterInstanceParam{}, fmt.Errorf("编码服务 %s 的 endpoint: %w", service.Name, err)
	}
	param.Metadata = make(map[string]string, len(service.Metadata)+2)
	maps.Copy(param.Metadata, service.Metadata)
	param.Metadata[endpointsMetadata] = string(endpoints)
	param.Metadata["version"] = service.Version
	return param, nil
}

// Register 按实际监听地址注册临时实例。中途失败时尝试撤销本次注册。
func (r *Registry) Register(ctx context.Context, service *registry.ServiceInstance) error {
	param, err := r.instanceParam(service)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	ok, err := r.client.RegisterInstance(param)
	if err != nil || !ok {
		return errors.Join(fmt.Errorf("Nacos 注册服务 %s 失败", service.Name), r.deregister(param))
	}
	if err := ctx.Err(); err != nil {
		return errors.Join(err, r.deregister(param))
	}
	return nil
}

// Deregister 按与注册一致的服务名、分组和监听地址注销临时实例。
func (r *Registry) Deregister(_ context.Context, service *registry.ServiceInstance) error {
	param, err := r.instanceParam(service)
	if err != nil {
		return err
	}
	return r.deregister(param)
}

// deregister 使用注册时的服务、分组和监听地址注销实例。
func (r *Registry) deregister(param vo.RegisterInstanceParam) error {
	ok, err := r.client.DeregisterInstance(vo.DeregisterInstanceParam{
		Ip: param.Ip, Port: param.Port, ServiceName: param.ServiceName,
		GroupName: param.GroupName, Ephemeral: param.Ephemeral,
	})
	if err != nil || !ok {
		return fmt.Errorf("Nacos 注销服务 %s 失败", param.ServiceName)
	}
	return nil
}

// GetService 返回启用且健康的实例。SDK I/O 由配置的超时约束。
func (r *Registry) GetService(ctx context.Context, name string) ([]*registry.ServiceInstance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	service, err := r.client.GetService(vo.GetServiceParam{ServiceName: name, GroupName: r.group})
	if err != nil {
		return nil, fmt.Errorf("Nacos 查询服务 %s 失败", name)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	instances := make([]*registry.ServiceInstance, 0, len(service.Hosts))
	for _, host := range service.Hosts {
		var endpoints []string
		if !host.Healthy || !host.Enable || host.Weight <= 0 ||
			json.Unmarshal([]byte(host.Metadata[endpointsMetadata]), &endpoints) != nil || len(endpoints) == 0 {
			continue
		}
		instances = append(instances, &registry.ServiceInstance{
			ID: host.InstanceId, Name: name, Version: host.Metadata["version"],
			Metadata: maps.Clone(host.Metadata), Endpoints: endpoints,
		})
	}
	return instances, nil
}
