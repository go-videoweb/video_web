"""离线检查部署清单和配置契约，不读取 local/ 或连接 Kubernetes API。"""

import argparse
import json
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


def validate_ephemeral_storage(document):
    """校验学习环境只使用 Pod 局部磁盘卷，拒绝持久卷、主机目录和内存盘回退。
    输入：单个 Kubernetes 资源；非工作负载只检查是否声明持久存储资源。
    输出：约束满足时返回 None，否则抛出 ValueError；不读取数据或访问集群。
    """
    kind = document["kind"]
    name = document["metadata"]["name"]
    require(kind not in ("StorageClass", "PersistentVolume", "PersistentVolumeClaim"), f"Persistent storage resource: {name}")
    if kind not in ("Deployment", "StatefulSet", "Job"):
        return
    spec = document["spec"]
    if kind in ("Deployment", "StatefulSet"):
        require(spec.get("replicas") == 1, f"Single-node replicas: {name}")
    require("volumeClaimTemplates" not in spec, f"Persistent claim templates: {name}")
    pod = spec["template"]["spec"]
    volumes = {volume["name"]: volume for volume in pod.get("volumes", [])}
    for volume in volumes.values():
        sources = set(volume) - {"name"}
        require(len(sources) == 1 and sources <= {"emptyDir", "secret", "configMap"}, f"Non-ephemeral volume: {name}/{volume['name']}")
        if "emptyDir" in volume:
            require(volume["emptyDir"].get("medium", "") == "", f"Memory-backed volume: {name}/{volume['name']}")
    expected = {"data"} if kind == "StatefulSet" else {"resources", "tmp"} if name.startswith("vw-") else set()
    require(all("emptyDir" in volumes.get(key, {}) for key in expected), f"Missing data emptyDir: {name}")
    mounted = {mount["name"] for container in pod["containers"] for mount in container.get("volumeMounts", [])}
    require(expected <= mounted, f"Unmounted data emptyDir: {name}")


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


def main():
    """检查引用、调度、临时卷、配置契约和可选 shell 语法，输出检查数量。"""
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--kubectl", default="kubectl")
    parser.add_argument("--shell", help="可选的 bash 可执行文件路径，仅通过 -n 检查语法")
    parser.add_argument("--schema", type=Path, help="可选的官方 Kubernetes OpenAPI v2 JSON 文件，完全离线校验")
    args = parser.parse_args()
    customization = load_documents(ROOT / "kustomization.yaml")[0]
    files = [ROOT / item for item in customization["resources"]]
    documents = [doc for path in files for doc in load_documents(path)]
    identities = [(doc["kind"], doc["metadata"].get("namespace"), doc["metadata"]["name"]) for doc in documents]
    require(len(identities) == len(set(identities)), "Duplicate resource identity")
    rendered = list(yaml.load_all(run_check([args.kubectl, "kustomize", str(ROOT)]), Loader=UniqueKeyLoader))
    require(set(identities) == {(doc["kind"], doc["metadata"].get("namespace"), doc["metadata"]["name"]) for doc in rendered}, "Kustomize namespace/resource mismatch")
    for document in documents + rendered:
        validate_ephemeral_storage(document)
        validate_worker_placement(document)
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
                require(labels.get("app.kubernetes.io/part-of") == "videoweb", f"NetworkPolicy project label: {path.name}/{doc['metadata']['name']}")
    if args.schema:
        from jsonschema import Draft4Validator

        schema = json.loads(args.schema.read_text(encoding="utf-8-sig"))
        definitions = schema["definitions"]
        kinds = {
            (gvk["group"], gvk["version"], gvk["kind"]): key
            for key, definition in definitions.items()
            for gvk in definition.get("x-kubernetes-group-version-kind", [])
        }
        for doc in rendered + load_documents(ROOT / "01-secrets.example.yaml"):
            group, version = doc["apiVersion"].split("/") if "/" in doc["apiVersion"] else ("", doc["apiVersion"])
            key = kinds[(group, version, doc["kind"])]
            Draft4Validator({"$ref": "#/definitions/" + key, "definitions": definitions}).validate(doc)
    secret_documents = load_documents(ROOT / "01-secrets.example.yaml")
    secrets = {doc["metadata"]["name"]: set(doc["stringData"]) for doc in secret_documents}
    secret_namespaces = {doc["metadata"]["name"]: doc["metadata"]["namespace"] for doc in secret_documents}
    secrets.update({"elasticsearch-tls": {"tls.key", "tls.crt", "ca.crt"}})
    secret_namespaces["elasticsearch-tls"] = "videoweb"
    for name in ("vw-gateway", "vw-user", "vw-video"):
        secrets[name + "-config"] = {"config.yaml"}
        secret_namespaces[name + "-config"] = "videoweb"
    secrets["async-service-config"] = {"config.yaml"}
    secret_namespaces["async-service-config"] = "videoweb"
    config_maps = {doc["metadata"]["name"] for doc in documents if doc["kind"] == "ConfigMap"}
    workloads = [doc for doc in documents if doc["kind"] in ("Deployment", "StatefulSet", "Job")]
    scripts = []
    require(all(doc["metadata"]["namespace"] == "videoweb" for doc in secret_documents), "Secret example namespace")
    for doc in documents:
        name = doc["metadata"]["name"]
        if doc["kind"] != "Namespace":
            require(doc["metadata"].get("namespace") == "videoweb", f"Namespace: {name}")
        if doc["kind"] == "ConfigMap":
            scripts.extend(value for key, value in doc["data"].items() if key.endswith(".sh"))
        if doc["kind"] == "Service":
            require(doc["spec"].get("type", "ClusterIP") == "ClusterIP", f"Unexpected public service: {name}")
            matches = [w for w in workloads if w["metadata"]["namespace"] == doc["metadata"]["namespace"] and all(w["spec"]["template"]["metadata"]["labels"].get(k) == v for k, v in doc["spec"]["selector"].items())]
            require(matches, f"Service has no workload: {name}")
            ports = {p["name"] for w in matches for c in w["spec"]["template"]["spec"]["containers"] for p in c.get("ports", [])}
            require(all(p["targetPort"] in ports for p in doc["spec"]["ports"]), f"Service target port: {name}")
        if doc["kind"] == "NetworkPolicy":
            require(doc["metadata"]["namespace"] == "videoweb", f"Network policy namespace: {name}")
            require(doc["spec"]["podSelector"] == {"matchLabels": {"app.kubernetes.io/part-of": "videoweb"}}, f"Network policy affects unrelated pods: {name}")
            peers = [peer for rule in doc["spec"]["ingress"] for peer in rule["from"]]
            require(any("namespaceSelector" not in peer and peer.get("podSelector") == {"matchLabels": {"app.kubernetes.io/part-of": "videoweb"}} for peer in peers), f"Missing same-namespace project access: {name}")
            require(all("namespaceSelector" not in peer for peer in peers), f"Unexpected cross-namespace access: {name}")
    for doc in workloads:
        name = doc["metadata"]["name"]
        spec = doc["spec"]
        pod = spec["template"]["spec"]
        require(pod.get("automountServiceAccountToken") is False, f"Unnecessary API token: {name}")
        require(not pod.get("hostNetwork") and not pod.get("hostPID"), f"Host namespace: {name}")
        if name.startswith("vw-"):
            require(spec["replicas"] == 1 and spec["strategy"]["type"] == "Recreate", f"Fixed Consul ID: {name}")
            require(any(env.get("name") == "CONSUL_HTTP_ADDR" and env.get("value") == "http://consul.videoweb.svc.cluster.local:8500" for env in pod["containers"][0]["env"]), f"Default Consul resolver: {name}")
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
        require(config["registry"]["consul"]["address"] == "consul.videoweb.svc.cluster.local:8500", f"Consul config: {name}")
        require(config["trace"]["endpoint"] == "http://jaeger.videoweb.svc.cluster.local:14268/api/traces", f"Tracing config: {name}")
    require("dtm_config" in configs["vw_gateway"]["dtm"], "Nested DTM protobuf config")
    require(configs["vw_gateway"]["dtm"]["dtm_config"]["target"] == "discovery:///dtm", "Registered DTM service name")
    require(configs["vw_gateway"]["dtm"]["dtm_config"]["endpoint"] == "grpc://dtm.videoweb.svc.cluster.local:36790", "DTM endpoint")
    for name in ("vw_user", "vw_video"):
        mysql = configs[name]["data"]["mysql"]
        require(mysql["database"] == "videoweb", f"Unified MySQL database: {name}")
        require(mysql["host"] == "mysql.videoweb.svc.cluster.local" and mysql["port"] == "3306", f"MySQL endpoint: {name}")
    # 异步服务不需要数据库或监听端口，只通过 RabbitMQ 和 Consul 调用注销续办 RPC。
    worker_config = load_documents(ROOT / "config" / APP_CONFIG_FILES["async_service"])[0]
    configs["async_service"] = worker_config
    require(worker_config["registry"]["consul"]["address"] == configs["vw_user"]["registry"]["consul"]["address"], "Async Consul config")
    require(worker_config["trace"]["endpoint"] == "http://jaeger.videoweb.svc.cluster.local:14268/api/traces", "Async tracing endpoint")
    require(worker_config["rabbit"] == configs["vw_user"]["data"]["rabbit"], "Retry producer/consumer connection mismatch")
    require(worker_config["rabbit"]["host"] == "rabbitmq.videoweb.svc.cluster.local", "Async RabbitMQ address")
    require(worker_config["rabbit"]["password"] == next(doc for doc in secret_documents if doc["metadata"]["name"] == "rabbitmq-auth")["stringData"]["password"], "Retry RabbitMQ credentials")
    require(worker_config["retry"] == {"max_concurrency": 500, "rpc_timeout": "120s"}, "Async retry settings")
    worker = next(doc for doc in workloads if doc["metadata"]["name"] == "async-service")
    require(worker["spec"]["strategy"]["type"] == "Recreate", "Async update strategy")
    container = worker["spec"]["template"]["spec"]["containers"][0]
    require(container["image"] == "videoweb/async_service:k3s", "Async image")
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
