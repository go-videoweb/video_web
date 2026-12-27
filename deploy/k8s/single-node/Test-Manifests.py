"""离线检查部署清单和配置契约，不读取 local/ 或连接 Kubernetes API。"""

import argparse
import json
import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent
# 应用名与带编号的示例文件分开，避免文件排序约定改变应用及 Secret 名称。
APP_CONFIG_FILES = {
    "vw_user": "20-vw_user.example.yaml",
    "vw_video": "21-vw_video.example.yaml",
    "vw_gateway": "22-vw_gateway.example.yaml",
    "async_service": "23-async_service.example.yaml",
}
sys.path.insert(0, str(ROOT.parent / ".tools"))
sys.path.insert(0, str(ROOT / ".tools"))
import yaml


class UniqueKeyLoader(yaml.SafeLoader):
    """拒绝重复 YAML 键，避免配置被后一个同名键静默覆盖。"""


def unique_mapping(loader, node, deep=False):
    """读取 YAML 映射并检查键唯一性，重复时报告源文件行号。"""
    result = {}
    for key_node, value_node in node.value:
        key = loader.construct_object(key_node, deep=deep)
        if key in result:
            raise ValueError(f"Duplicate key {key} at line {key_node.start_mark.line + 1}")
        result[key] = loader.construct_object(value_node, deep=deep)
    return result


UniqueKeyLoader.add_constructor(yaml.resolver.BaseResolver.DEFAULT_MAPPING_TAG, unique_mapping)


def load_documents(path):
    """按 UTF-8 解析 YAML 文档，忽略空文档，不执行任何配置内容。"""
    return [doc for doc in yaml.load_all(path.read_text(encoding="utf-8-sig"), Loader=UniqueKeyLoader) if doc]


def require(condition, message):
    """静态约束不满足时终止检查，保留可定位的错误原因。"""
    if not condition:
        raise ValueError(message)


def run_check(command, source=None):
    """运行离线解析子进程，失败时抛错；调用者只传入校验命令。"""
    result = subprocess.run(command, input=source, text=True, encoding="utf-8", capture_output=True)
    require(result.returncode == 0, result.stderr)
    return result.stdout


# 显式命名的 PVC 保持跨 Pod 的稳定引用，便于已有 VolSync 按 sourcePVC 备份。
STORAGE_VOLUMES = {
    "mysql": {"data": "mysql-data"},
    "redis": {"data": "redis-data"},
    "nacos": {"data": "nacos-data"},
    "rabbitmq": {"data": "rabbitmq-data"},
    "elasticsearch": {"data": "elasticsearch-data"},
    "mongodb": {"data": "mongodb-data", "keyfile": "mongodb-keyfile"},
    "vw-user": {"resources": "vw-user-resources", "tmp": "vw-user-tmp"},
    "vw-video": {"resources": "vw-video-resources", "tmp": "vw-video-tmp"},
    "vw-gateway": {"resources": "vw-gateway-resources", "tmp": "vw-gateway-tmp"},
    "async-service": {"tmp": "async-service-tmp"},
}

NGINX_LABELS = {
    "app.kubernetes.io/name": "videoweb-nginx",
    "app.kubernetes.io/component": "edge-proxy",
}
NGINX_BACKENDS = {
    "frontend": ("app", "vw-frontend", 8080),
    "kibana": ("app.kubernetes.io/name", "kibana", 5601),
}


def validate_local_storage(document):
    """校验 local-path/RWO 卷、稳定引用与单副本，不读取磁盘或调用集群。"""
    kind = document["kind"]
    name = document["metadata"]["name"]
    require(kind not in ("StorageClass", "PersistentVolume"), f"Unexpected storage administration: {name}")
    if kind == "PersistentVolumeClaim":
        spec = document["spec"]
        require(document["metadata"].get("namespace") == "videoweb", f"PVC namespace: {name}")
        require(spec.get("storageClassName") == "local-path", f"PVC storage class: {name}")
        require(spec.get("accessModes") == ["ReadWriteOnce"], f"PVC access mode: {name}")
        require(spec.get("volumeMode", "Filesystem") == "Filesystem", f"PVC volume mode: {name}")
        require("volumeName" not in spec and "selector" not in spec, f"Manually pinned PVC: {name}")
        size = spec.get("resources", {}).get("requests", {}).get("storage")
        require(isinstance(size, str) and re.fullmatch(r"[1-9][0-9]*(Ki|Mi|Gi|Ti)", size) is not None, f"PVC capacity: {name}")
        return
    if kind not in ("Deployment", "StatefulSet", "Job"):
        return
    spec = document["spec"]
    if kind in ("Deployment", "StatefulSet"):
        require(spec.get("replicas") == 1, f"Single-node replicas: {name}")
    require("volumeClaimTemplates" not in spec, f"Use explicit PVC resources: {name}")
    pod = spec["template"]["spec"]
    volumes = {volume["name"]: volume for volume in pod.get("volumes", [])}
    for volume in volumes.values():
        if name in ("vw-frontend", "videoweb-nginx") and volume == {"name": "temp", "emptyDir": {}}:
            # Nginx 以只读根文件系统运行，启动配置和缓冲文件写入临时目录。
            require({"name": "temp", "mountPath": "/tmp"} in pod["containers"][0]["volumeMounts"], f"Nginx writable /tmp: {name}")
            continue
        if volume["name"] == "job-status" and name in ("vw-user", "vw-video", "vw-gateway", "async-service"):
            # 等待容器只需要短期令牌和 API 的 CA，禁止投影其他 Secret 或给业务容器挂载。
            require(volume == {"name": "job-status", "projected": {"sources": [
                {"serviceAccountToken": {"path": "token", "expirationSeconds": 600}},
                {"configMap": {"name": "kube-root-ca.crt", "items": [{"key": "ca.crt", "path": "ca.crt"}]}},
            ]}}, f"Unexpected Job credentials: {name}")
            readers = [c["name"] for c in pod["containers"] + pod.get("initContainers", [])
                       for m in c.get("volumeMounts", []) if m["name"] == "job-status"]
            require(readers == ["wait-for-nacos-config"], f"Job token exposed: {name}")
            continue
        sources = set(volume) - {"name"}
        require(len(sources) == 1 and sources <= {"persistentVolumeClaim", "secret", "configMap"}, f"Non-PVC storage source: {name}/{volume['name']}")
    expected = STORAGE_VOLUMES.get(name, {})
    for volume_name, claim in expected.items():
        reference = volumes.get(volume_name, {}).get("persistentVolumeClaim", {})
        require(reference.get("claimName") == claim and not reference.get("readOnly"), f"Missing or changed PVC: {name}/{volume_name}")
    actual = {key for key, volume in volumes.items() if "persistentVolumeClaim" in volume}
    require(actual == set(expected), f"Unexpected PVC mount: {name}")
    mounts = [mount for container in pod["containers"] for mount in container.get("volumeMounts", [])]
    require(set(expected) <= {mount["name"] for mount in mounts}, f"Unmounted PVC: {name}")
    writable = {mount["name"] for mount in mounts if not mount.get("readOnly")}
    require(set(expected) - {"keyfile"} <= writable, f"Unmounted writable PVC: {name}")
    if name == "mongodb":
        require(any(mount["name"] == "keyfile" and mount.get("readOnly") for mount in mounts), "MongoDB keyfile must be read-only in main container")
        init_mounts = [mount for container in pod.get("initContainers", []) for mount in container.get("volumeMounts", [])]
        require(any(mount["name"] == "keyfile" and not mount.get("readOnly") for mount in init_mounts), "MongoDB keyfile requires writable init mount")
    if kind == "Deployment" and expected:
        require(spec.get("strategy", {}).get("type") == "Recreate", f"PVC deployment strategy: {name}")


def validate_storage_references(documents):
    """同命名空间 PVC 必须存在且独立使用，防止跨服务误共享或默认聚合遗漏。"""
    claims = {(doc["metadata"].get("namespace"), doc["metadata"]["name"]): doc for doc in documents if doc["kind"] == "PersistentVolumeClaim"}
    require(len(claims) == sum(doc["kind"] == "PersistentVolumeClaim" for doc in documents), "Duplicate PVC identity")
    used = set()
    for document in documents:
        validate_local_storage(document)
        if document["kind"] not in ("Deployment", "StatefulSet", "Job"):
            continue
        for volume in document["spec"]["template"]["spec"].get("volumes", []):
            if "persistentVolumeClaim" not in volume:
                continue
            key = (document["metadata"]["namespace"], volume["persistentVolumeClaim"]["claimName"])
            require(key in claims, f"Missing same-namespace PVC: {key}")
            require(key not in used, f"PVC shared by workloads: {key}")
            used.add(key)
    require(used == set(claims), "Unused PVC declaration")


def validate_worker_placement(document):
    """校验工作节点硬限制和软偏好，防止将备用节点排除或绕过调度器。"""
    if document["kind"] not in ("Deployment", "StatefulSet", "Job"):
        return
    name = document["metadata"]["name"]
    pod = document["spec"]["template"]["spec"]
    require(pod.get("nodeSelector") == {"workload": "heavy"}, f"Worker placement: {name}")
    require("nodeName" not in pod, f"Pinned node: {name}")
    expected = {
        "nodeAffinity": {
            "preferredDuringSchedulingIgnoredDuringExecution": [{
                "weight": 100,
                "preference": {"matchExpressions": [{
                    "key": "videoweb.io/preferred-worker",
                    "operator": "In",
                    "values": ["true"],
                }]},
            }],
        },
    }
    require(pod.get("affinity") == expected, f"Preferred worker placement: {name}")


def openapi_type(schema):
    """识别 Kubernetes OpenAPI v2 用 format 标记的整数或字符串字段。"""
    if schema.get("format") == "int-or-string" and schema.get("type") == "string":
        schema["type"] = ["integer", "string"]
    return schema


def main():
    """检查引用、调度、local-path 卷、配置契约和可选 shell 语法，输出检查数量。"""
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--kubectl", default="kubectl")
    parser.add_argument("--shell", help="可选的 bash 可执行文件路径，仅通过 -n 检查语法")
    parser.add_argument("--schema", type=Path, help="可选的官方 Kubernetes OpenAPI v2 JSON 文件，完全离线校验")
    args = parser.parse_args()
    customization = load_documents(ROOT / "kustomization.yaml")[0]
    files = [ROOT / item for item in customization["resources"]]
    documents = [doc for path in files for doc in load_documents(path)]
    rendered = list(yaml.load_all(run_check([args.kubectl, "kustomize", str(ROOT)]), Loader=UniqueKeyLoader))
    # 生成的 ConfigMap 同样参与资源身份、命名空间和挂载引用检查。
    for generator in customization.get("configMapGenerator", []):
        name = generator["name"]
        pattern = re.escape(name)
        if not generator.get("options", {}).get("disableNameSuffixHash"):
            pattern += r"-[a-z0-9]{10}"
        matches = [
            doc for doc in rendered
            if doc["kind"] == "ConfigMap" and doc["metadata"].get("namespace") == generator["namespace"]
            and re.fullmatch(pattern, doc["metadata"]["name"])
        ]
        require(len(matches) == 1, f"Generated ConfigMap: {name}")
        expected = {
            Path(file).name: (ROOT / file).read_bytes().decode("utf-8")
            for file in generator["files"]
        }
        require(matches[0]["data"] == expected, f"Generated ConfigMap content: {name}")
        documents.append(matches[0])
    identities = [(doc["kind"], doc["metadata"].get("namespace"), doc["metadata"]["name"]) for doc in documents]
    require(len(identities) == len(set(identities)), "Duplicate resource identity")
    require(set(identities) == {(doc["kind"], doc["metadata"].get("namespace"), doc["metadata"]["name"]) for doc in rendered}, "Kustomize namespace/resource mismatch")
    # 生成结果必须包含完整的初始化文件，并按脚本约定分到两个挂载目录。
    for name, init_files in {
        "mysql-bootstrap": ("01-databases.sh", "02-videoweb.sh", "03-dtm.sh"),
        "mysql-schema-sql": ("videoweb_init.sql", "dtm_barrier_init.sql", "dtm_init.sql"),
    }.items():
        doc = next(doc for doc in rendered if (doc["kind"], doc["metadata"].get("namespace"), doc["metadata"]["name"]) == ("ConfigMap", "videoweb", name))
        expected = {file: (ROOT / "mysql-init" / file).read_text(encoding="utf-8") for file in init_files}
        require(doc["data"] == expected, f"Rendered MySQL initialization: {name}")
    for document in documents + rendered:
        validate_local_storage(document)
        validate_worker_placement(document)
    validate_storage_references(documents)
    validate_storage_references(rendered)
    namespace_documents = load_documents(ROOT / "00-namespace.yaml")
    require([doc["metadata"]["name"] for doc in namespace_documents] == ["videoweb"], "Single-node namespace scope")
    # 默认和可选清单、凭据示例均统一到项目命名空间；不再在本目录创建 infrastructure 对象。
    for path in ROOT.glob("*.yaml"):
        if path.name == "kustomization.yaml":
            continue
        for doc in load_documents(path):
            if doc["kind"] != "Namespace":
                require(doc["metadata"].get("namespace") == "videoweb", f"Project namespace: {path.name}/{doc['metadata']['name']}")
            if doc["kind"] in ("Deployment", "StatefulSet", "Job"):
                labels = doc["spec"]["template"].get("metadata", {}).get("labels", {})
                name = doc["metadata"]["name"]
                if name == "videoweb-nginx":
                    require(labels == NGINX_LABELS, "Nginx must match only its dedicated project policies")
                else:
                    require(labels.get("app.kubernetes.io/part-of") == "videoweb", f"NetworkPolicy project label: {path.name}/{name}")
    # 可选 MongoDB 的数据/keyfile PVC 与默认资源一并验证；不让默认部署依赖 MongoDB。
    optional = load_documents(ROOT / "90-mongodb.yaml") + load_documents(ROOT / "91-mongodb-init.yaml")
    validate_storage_references(documents + optional)
    if args.schema:
        from jsonschema import Draft4Validator

        schema = json.loads(args.schema.read_text(encoding="utf-8-sig"), object_hook=openapi_type)
        definitions = schema["definitions"]
        kinds = {
            (gvk["group"], gvk["version"], gvk["kind"]): key
            for key, definition in definitions.items()
            for gvk in definition.get("x-kubernetes-group-version-kind", [])
        }
        for doc in rendered + optional + load_documents(ROOT / "01-secrets.example.yaml"):
            group, version = doc["apiVersion"].split("/") if "/" in doc["apiVersion"] else ("", doc["apiVersion"])
            key = kinds[(group, version, doc["kind"])]
            Draft4Validator({"$ref": "#/definitions/" + key, "definitions": definitions}).validate(doc)
    secret_documents = load_documents(ROOT / "01-secrets.example.yaml")
    secrets = {doc["metadata"]["name"]: set(doc["stringData"]) for doc in secret_documents}
    secret_namespaces = {doc["metadata"]["name"]: doc["metadata"]["namespace"] for doc in secret_documents}
    require(len(secrets) == len(secret_documents), "Duplicate Secret example")
    require(secrets.get("elasticsearch-tls") == {"tls.key", "tls.crt", "ca.crt"}, "Elasticsearch TLS Secret keys")
    for name in APP_CONFIG_FILES:
        secret_name = f"{name.replace('_', '-')}-config"
        require(secrets.get(secret_name) == {"config.yaml"}, f"Application config Secret keys: {secret_name}")
    config_maps = {doc["metadata"]["name"] for doc in documents if doc["kind"] == "ConfigMap"}
    # 已有集群可用同一 Kustomization 的标签选择器只应用入口资源。
    nginx_resources = [
        (doc["kind"], doc["metadata"]["name"])
        for doc in rendered
        if doc["metadata"].get("labels", {}).get("app.kubernetes.io/name") == "videoweb-nginx"
    ]
    nginx_config, = [name for kind, name in nginx_resources if kind == "ConfigMap"]
    require(re.fullmatch(r"videoweb-nginx-config-[a-z0-9]{10}", nginx_config) is not None, "Versioned Nginx configuration")
    expected_nginx_resources = {
        ("Deployment", "videoweb-nginx"),
        ("Service", "videoweb-nginx"),
        ("ConfigMap", nginx_config),
        ("NetworkPolicy", "videoweb-nginx-https"),
    }
    expected_nginx_resources.update(("NetworkPolicy", f"videoweb-{key}-from-nginx") for key in NGINX_BACKENDS)
    require(set(nginx_resources) == expected_nginx_resources, "Nginx resources selected by label")
    workloads = [doc for doc in rendered if doc["kind"] in ("Deployment", "StatefulSet", "Job")]
    scripts = []
    require(all(doc["metadata"]["namespace"] == "videoweb" for doc in secret_documents), "Secret example namespace")
    exposed_services = set()
    for doc in rendered:
        name = doc["metadata"]["name"]
        if doc["kind"] != "Namespace":
            require(doc["metadata"].get("namespace") == "videoweb", f"Namespace: {name}")
        if doc["kind"] == "ConfigMap":
            scripts.extend(value for key, value in doc["data"].items() if key.endswith(".sh"))
        if doc["kind"] == "Service":
            spec = doc["spec"]
            require(not spec.get("externalIPs"), f"Unexpected external IPs: {name}")
            if name == "videoweb-nginx":
                require(spec["type"] == "NodePort" and spec.get("externalTrafficPolicy") == "Cluster", "Nginx HTTP NodePort must support cross-node forwarding")
                require(len(spec["ports"]) == 1, "Nginx must expose exactly one port")
                port = spec["ports"][0]
                require(port["port"] == 80 and port["targetPort"] == "http" and port.get("protocol", "TCP") == "TCP" and port.get("nodePort") == 30081, "Nginx HTTP port")
                exposed_services.add(name)
            else:
                require(spec.get("type", "ClusterIP") == "ClusterIP", f"Unexpected public service: {name}")
                require(all("nodePort" not in port for port in spec["ports"]), f"Unexpected NodePort: {name}")
            matches = [w for w in workloads if w["metadata"]["namespace"] == doc["metadata"]["namespace"] and all(w["spec"]["template"]["metadata"]["labels"].get(k) == v for k, v in doc["spec"]["selector"].items())]
            require(matches, f"Service has no workload: {name}")
            ports = {p["name"] for w in matches for c in w["spec"]["template"]["spec"]["containers"] for p in c.get("ports", [])}
            require(all(p["targetPort"] in ports for p in doc["spec"]["ports"]), f"Service target port: {name}")
        if doc["kind"] == "NetworkPolicy":
            require(doc["metadata"]["namespace"] == "videoweb", f"Network policy namespace: {name}")
            if name == "videoweb-nginx-https":
                require(doc["spec"] == {
                    "podSelector": {"matchLabels": NGINX_LABELS},
                    "policyTypes": ["Ingress"],
                    "ingress": [{"ports": [{"protocol": "TCP", "port": 8080}]}],
                }, "Default Nginx ingress must expose only HTTP")
                continue
            if name.endswith("-from-nginx"):
                key = name.removeprefix("videoweb-").removesuffix("-from-nginx")
                require(key in NGINX_BACKENDS, f"Unexpected Nginx backend policy: {name}")
                label, backend, port = NGINX_BACKENDS[key]
                require(doc["spec"] == {
                    "podSelector": {"matchLabels": {"app.kubernetes.io/part-of": "videoweb", label: backend}},
                    "policyTypes": ["Ingress"],
                    "ingress": [{
                        "from": [{"podSelector": {"matchLabels": NGINX_LABELS}}],
                        "ports": [{"protocol": "TCP", "port": port}],
                    }] if key == "frontend" else [],
                }, f"Nginx policy must allow only its backend port: {name}")
                continue
            require(doc["spec"]["podSelector"] == {"matchLabels": {"app.kubernetes.io/part-of": "videoweb"}}, f"Network policy affects unrelated pods: {name}")
            peers = [peer for rule in doc["spec"]["ingress"] for peer in rule["from"]]
            require(any("namespaceSelector" not in peer and peer.get("podSelector") == {"matchLabels": {"app.kubernetes.io/part-of": "videoweb"}} for peer in peers), f"Missing same-namespace project access: {name}")
            require(all("namespaceSelector" not in peer for peer in peers), f"Unexpected cross-namespace access: {name}")
    require(exposed_services == {"videoweb-nginx"}, "Expected Nginx as the only external service")
    for doc in workloads:
        name = doc["metadata"]["name"]
        spec = doc["spec"]
        pod = spec["template"]["spec"]
        module = name.replace("-", "_")
        if module in APP_CONFIG_FILES:
            image = f"registry.home.arpa:5000/videoweb/{module}:v0.2.0"
            require(any(c["name"] == name and c["image"] == image for c in pod["containers"]), f"Backend image: {name}")
            if module != "async_service":
                require(any(c["name"] == "prepare-resources" and c["image"] == image for c in pod["initContainers"]), f"Resource preparation image: {name}")
        if name == "videoweb-nginx":
            require(any(volume.get("configMap", {}).get("name") == nginx_config for volume in pod.get("volumes", [])), "Nginx must mount the generated configuration")
        require(pod.get("automountServiceAccountToken") is False, f"Unnecessary API token: {name}")
        require(not pod.get("hostNetwork") and not pod.get("hostPID"), f"Host namespace: {name}")
        if name in ("vw-user", "vw-video", "vw-gateway"):
            require(spec["replicas"] == 1 and spec["strategy"]["type"] == "Recreate", f"Single service replica: {name}")
        if doc["kind"] == "StatefulSet":
            require(("Service", doc["metadata"]["namespace"], spec["serviceName"]) in identities, f"Headless service: {name}")
        volumes = {volume["name"]: volume for volume in pod.get("volumes", [])}
        mount_names = set(volumes)
        for volume in volumes.values():
            require("hostPath" not in volume, f"Unexpected hostPath: {name}")
            if "secret" in volume:
                reference = volume["secret"]
                require(reference["secretName"] in secrets, f"Secret volume: {name}")
                require(secret_namespaces[reference["secretName"]] == doc["metadata"]["namespace"], f"Cross-namespace Secret volume: {name}")
                require(all(item["key"] in secrets[reference["secretName"]] for item in reference.get("items", [])), f"Secret item: {name}")
            if "configMap" in volume:
                require(volume["configMap"]["name"] in config_maps, f"ConfigMap volume: {name}")
        for container in pod["containers"] + pod.get("initContainers", []):
            require(all(not port.get("hostPort") for port in container.get("ports", [])), f"Unexpected host port: {name}")
            require(":" in container["image"] and not container["image"].endswith(":latest"), f"Image tag: {name}")
            require(all(part in container["resources"] for part in ("requests", "limits")), f"Resource budget: {name}")
            require(not container.get("securityContext", {}).get("privileged"), f"Privileged container: {name}")
            require(all(mount["name"] in mount_names for mount in container.get("volumeMounts", [])), f"Volume mount: {name}")
            for env in container.get("env", []):
                reference = env.get("valueFrom", {}).get("secretKeyRef")
                if reference:
                    require(reference["name"] in secrets and reference["key"] in secrets[reference["name"]], f"Secret env: {name}/{env['name']}")
                    require(secret_namespaces[reference["name"]] == doc["metadata"]["namespace"], f"Cross-namespace Secret env: {name}")
            command = container.get("command", [])
            if command[:2] == ["sh", "-ec"]:
                scripts.append(command[2])
            for key in ("startupProbe", "readinessProbe", "livenessProbe"):
                command = container.get(key, {}).get("exec", {}).get("command", [])
                if command[:2] == ["sh", "-ec"]:
                    scripts.append(command[2])
    configs = {name: load_documents(ROOT / "config" / APP_CONFIG_FILES[name])[0] for name in ("vw_gateway", "vw_user", "vw_video")}
    for name, config in configs.items():
        redis = config["data"]["redis_cluster"]
        require(redis["host"] == "redis-0.redis-headless.videoweb.svc.cluster.local" and redis["port"] == ["6379"], f"Redis client contract: {name}")
        require(config["registry"]["nacos"]["address"] == "nacos.videoweb.svc.cluster.local:8848", f"Nacos config: {name}")
        require(config["trace"]["endpoint"] == "http://jaeger.videoweb.svc.cluster.local:14268/api/traces", f"Tracing config: {name}")
    require("dtm_config" in configs["vw_gateway"]["dtm"], "Nested DTM protobuf config")
    dtm_config = configs["vw_gateway"]["dtm"]["dtm_config"]
    require(dtm_config["user_endpoint"] == "vw-user.videoweb.svc.cluster.local:9001", "DTM user callback")
    require(dtm_config["video_endpoint"] == "vw-video.videoweb.svc.cluster.local:9002", "DTM video callback")
    nacos_service = next(doc for doc in rendered if doc["kind"] == "Service" and doc["metadata"]["name"] == "nacos")
    require(nacos_service["spec"].get("type", "ClusterIP") == "ClusterIP", "Nacos internal service")
    require({port["port"] for port in nacos_service["spec"]["ports"]} == {8848, 9848}, "Nacos client API and gRPC ports")
    require(configs["vw_gateway"]["dtm"]["dtm_config"]["target"] == "dtm.videoweb.svc.cluster.local:36790", "DTM coordinator Service")
    for name in ("vw_user", "vw_video"):
        mysql = configs[name]["data"]["mysql"]
        require(mysql["database"] == "videoweb", f"Unified MySQL database: {name}")
        require(mysql["host"] == "mysql.videoweb.svc.cluster.local" and mysql["port"] == "3306", f"MySQL endpoint: {name}")
    # DTM 和启动检查使用同一份 MySQL 凭据，协调表随 MySQL 初始化。
    dtm = next(doc for doc in workloads if doc["metadata"]["name"] == "dtm")
    dtm_pod = dtm["spec"]["template"]["spec"]
    dtm_env = {entry["name"]: entry for entry in dtm_pod["containers"][0]["env"]}
    for field, value in {
        "STORE_DRIVER": "mysql",
        "STORE_HOST": "mysql.videoweb.svc.cluster.local",
        "STORE_PORT": "3306",
        "STORE_USER": "dtm",
        "STORE_DB": "dtm",
        "LOG_LEVEL": "warn",
    }.items():
        require(dtm_env[field].get("value") == value, f"DTM MySQL config: {field}")
    mysql = next(doc for doc in workloads if doc["metadata"]["name"] == "mysql")
    mysql_env = {entry["name"]: entry for entry in mysql["spec"]["template"]["spec"]["containers"][0]["env"]}
    dtm_wait = next(c for c in dtm_pod["initContainers"] if c["name"] == "wait-for-dtm-mysql")
    wait_env = {entry["name"]: entry for entry in dtm_wait["env"]}
    expected_credential = {"name": "mysql-auth", "key": "dtm-password"}
    for env in (mysql_env["MYSQL_DTM_PASSWORD"], wait_env["MYSQL_PWD"], dtm_env["STORE_PASSWORD"]):
        require(env["valueFrom"]["secretKeyRef"] == expected_credential, "DTM MySQL credential mismatch")
    dtm_ddl = (ROOT / "mysql-init" / "dtm_init.sql").read_text(encoding="utf-8")
    for table in ("trans_global", "trans_branch_op", "kv"):
        require(re.search(rf"^CREATE TABLE IF NOT EXISTS dtm\.{table}\b", dtm_ddl, re.IGNORECASE | re.MULTILINE), f"Missing DTM table: {table}")
        require(f"FROM {table} LIMIT 0" in dtm_wait["command"][2], f"Missing readiness SQL: {table}")
    require(not re.search(r"^\s*DROP\s", dtm_ddl, re.IGNORECASE | re.MULTILINE), "Destructive DTM bootstrap SQL")
    # 异步服务不需要数据库或监听端口，只通过 RabbitMQ 和 Nacos 调用注销续办 RPC。
    worker_config = load_documents(ROOT / "config" / APP_CONFIG_FILES["async_service"])[0]
    configs["async_service"] = worker_config
    require(worker_config["registry"]["nacos"]["address"] == configs["vw_user"]["registry"]["nacos"]["address"], "Async Nacos config")
    require(worker_config["trace"]["endpoint"] == "http://jaeger.videoweb.svc.cluster.local:14268/api/traces", "Async tracing endpoint")
    require(worker_config["rabbit"] == configs["vw_user"]["data"]["rabbit"], "Retry producer/consumer connection mismatch")
    require(worker_config["rabbit"]["host"] == "rabbitmq.videoweb.svc.cluster.local", "Async RabbitMQ address")
    require(worker_config["rabbit"]["password"] == next(doc for doc in secret_documents if doc["metadata"]["name"] == "rabbitmq-auth")["stringData"]["password"], "Retry RabbitMQ credentials")
    require(worker_config["retry"] == {"max_concurrency": 500, "rpc_timeout": "120s"}, "Async retry settings")
    worker = next(doc for doc in workloads if doc["metadata"]["name"] == "async-service")
    require(worker["spec"]["strategy"]["type"] == "Recreate", "Async update strategy")
    container = worker["spec"]["template"]["spec"]["containers"][0]
    require("command" not in container, "Async must use the image ENTRYPOINT")
    require(container["args"] == ["-conf", "/etc/videoweb/config.yaml"], "Async config path")
    require(not container.get("ports"), "Async has no listening ports")
    redis_init = load_documents(ROOT / "12-redis-init.yaml")[0]
    require("redis-0.redis-headless.videoweb.svc.cluster.local" in redis_init["spec"]["template"]["spec"]["containers"][0]["command"][2], "Redis initialization DNS")
    mongo_init = load_documents(ROOT / "91-mongodb-init.yaml")[0]
    require(mongo_init["metadata"]["namespace"] == "videoweb", "Optional MongoDB initialization namespace")
    require("mongodb-0.mongodb-headless.videoweb.svc.cluster.local" in mongo_init["spec"]["template"]["spec"]["containers"][0]["command"][2], "Optional MongoDB initialization DNS")
    if args.shell:
        for script in scripts:
            run_check([args.shell, "-n"], script)
    print(f"Passed: {len(files)} manifests, {len(documents)} resources, {len(workloads)} workloads, {len(configs)} app configs, {len(scripts)} shell fragments. No cluster API calls.")


if __name__ == "__main__":
    main()
