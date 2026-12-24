# VideoWeb 独立 Nginx 入口

`videoweb-nginx` 是单节点清单中唯一的 NodePort Service。默认入口为 HTTP `30081`，上游为 `vw-frontend.videoweb.svc.cluster.local:80`。根目录的 `kustomization.yaml` 统一管理入口、策略和代理配置。

前端自带的 Nginx 继续将 `/api/` 转给 `vw-gateway:8001`，浏览器使用同一域名和端口访问页面与 API。两层代理的上传上限均为 260 MiB。

## 默认 HTTP 入口

默认入口直接以 IP 访问前端及同域 API。HTTP 会明文传输登录信息和会话令牌，建议在云防火墙中将 TCP 30081 限于测试机器的公网 IP，并使用测试账号。

业务已经部署时，从后端仓库根目录执行以下命令。此模式的 Nginx 不需要入口证书或 Consul 密码文件。

```sh
kubectl apply -k deploy/k8s/single-node -l app.kubernetes.io/name=videoweb-nginx
kubectl -n videoweb rollout status deployment/videoweb-nginx --timeout=180s
kubectl -n videoweb get svc videoweb-nginx
```

浏览器访问 `http://PUBLIC_IP:30081/`，将 `PUBLIC_IP` 换成公网服务器 IP。HTTP 模式使用 `externalTrafficPolicy: Cluster`。如果公网 IP 对应 k3s 节点且其 NodePort 可达，即使 Nginx 在另一台节点也能转发。公网服务器若在集群之外，需要先将其入口转发到集群节点。省略端口的 `http://PUBLIC_IP/` 使用 TCP 80，需要另行配置已有公网入口转发到 30081。

如果渲染时报 `videoweb-frontend-from-nginx` 重复，先同步同一版本的 `single-node/` 清单到执行 kubectl 的机器。新版 `02-network-policy.yaml` 只定义 `videoweb-internal`，前端放行策略由 `26-nginx-network-policy.yaml` 提供。同步后先运行 `kubectl kustomize` 验证渲染，再应用入口。

Kibana 和 Consul 仍可通过 Kubernetes API 的加密连接访问。在具有目标 kubeconfig 的客户端分别打开两个终端：

```sh
kubectl -n videoweb port-forward svc/kibana 5601:5601
kubectl -n videoweb port-forward svc/consul 8500:8500
```

然后打开 `http://127.0.0.1:5601/` 和 `http://127.0.0.1:8500/ui/`。如果 kubeconfig 只在公网服务器上，在服务器的两个 SSH 会话中保持上述 port-forward 运行，再从浏览器所在机器建立本地转发。将下面的用户和示例 IP 换成实际值。

```sh
ssh -N -L 5601:127.0.0.1:5601 -L 8500:127.0.0.1:8500 admin@203.0.113.10
```

## 可选 HTTPS 入口

[HTTPS 覆盖清单](../../overlays/single-node-https/kustomization.yaml) 使用同一个 Nginx Service。两种模式更新同一个对象，后一次应用决定当前入口。

| 浏览器示例地址 | Nginx 上游 Service | 放行的 Pod 端口 |
| --- | --- | --- |
| `https://video.home.arpa:30443/` | `vw-frontend.videoweb.svc.cluster.local:80` | TCP 8080 |
| `https://kibana.home.arpa:30443/` | `kibana.videoweb.svc.cluster.local:5601` | TCP 5601 |
| `https://consul.home.arpa:30443/ui/` | `consul.videoweb.svc.cluster.local:8500` | TCP 8500 |

## 配置域名、证书和管理端权限

1. 按需编辑 [HTTPS nginx.conf](../../overlays/single-node-https/nginx.conf) 中的三个域名。为所选域名准备一张覆盖全部域名的 TLS 证书，客户端须信任签发 CA。`home.arpa` 可使用内网 CA。
2. 在 Kibana 和 Consul 的 `server` 段分别填写管理机器的 IP 或可信 VPN 网段，将 `allow` 放在 `deny all` 之前。示例在填写白名单之前拒绝两个管理入口。NodePort 使用 `externalTrafficPolicy: Local` 保留客户端源地址。如果流量经过额外的 NAT，先核对 Nginx 日志里的源地址，再决定允许范围。
3. Kibana 使用本身的登录页。Consul 当前未启用 ACL，入口要求来源白名单和 Basic Auth。通过两项检查的账号可以访问 Consul HTTP API，包括 KV 管理，只为可信管理员配发该账号。

### 启用 HTTPS

从后端仓库根目录执行以下命令。把证书和密码文件放在被 Git 忽略的 `single-node/local/` 中。首次部署需要先创建命名空间和两个入口 Secret。已有同名 Secret 时通过现有凭据管理流程更新。

```sh
htpasswd -cB deploy/k8s/single-node/local/consul.htpasswd consul-admin

kubectl apply -f deploy/k8s/single-node/00-namespace.yaml

kubectl -n videoweb create secret tls videoweb-nginx-tls \
  --cert=deploy/k8s/single-node/local/nginx-tls.crt \
  --key=deploy/k8s/single-node/local/nginx-tls.key

kubectl -n videoweb create secret generic videoweb-nginx-consul-auth \
  --from-file=consul.htpasswd=deploy/k8s/single-node/local/consul.htpasswd
```

应用 HTTPS 入口。将来需要恢复 HTTP `30081` 时，重新应用上面的默认入口命令。

```sh
kubectl apply -k deploy/k8s/overlays/single-node-https -l app.kubernetes.io/name=videoweb-nginx
kubectl -n videoweb rollout status deployment/videoweb-nginx --timeout=180s
kubectl -n videoweb get pods -l app.kubernetes.io/name=videoweb-nginx -o wide
kubectl -n videoweb get svc
```

将三个域名解析到上一步显示的 **Nginx Pod 所在节点**的可达 IP，确保客户端能够访问该节点的 TCP 30443。若 Pod 调度到另一个节点，更新 DNS 或测试机器的 hosts。端口冲突时，在 HTTPS 覆盖清单中修改 `nodePort`，浏览器使用对应端口。

在 Service 列表中确认只有 `videoweb-nginx` 的类型为 `NodePort`。专用 NetworkPolicy 为入口放行表中的三个后端端口。修改 HTTPS 的 `nginx.conf` 后重新应用同一覆盖清单，ConfigMap 名称变化会触发 Pod 更新。

## 从另一台机器验证

- 打开前端并验证一次实际 API 请求。访问 `/healthz` 可检查反向代理到前端这一段。
- 从允许的机器访问 Kibana，确认显示登录页并能正常登录。若需要 Kibana 生成对外绝对链接，可将 `SERVER_PUBLICBASEURL` 设置为完整的外部地址，包括端口。
- 从允许的机器访问 Consul `/ui/`，确认 Basic Auth 生效。从未列入白名单的机器访问两个管理域名，应返回 HTTP 403。
- 若无法连接，先查 DNS、节点 IP 和 30443。若返回 502 或 504，再查入口日志和后端 EndpointSlice。Nginx 启动时解析三个上游 Service 的地址，若某个 Service 被删除后重建且 ClusterIP 改变，可重启入口 Pod 重新解析。

```sh
kubectl -n videoweb logs deployment/videoweb-nginx
kubectl -n videoweb get endpointslices -l 'kubernetes.io/service-name in (vw-frontend,kibana,consul,videoweb-nginx)'
```
