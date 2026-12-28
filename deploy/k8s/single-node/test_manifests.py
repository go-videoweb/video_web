"""验证 local-path 持久卷、引用和单实例约束，不调用集群或外部服务。"""

import copy
import importlib.util
import json
import os
import re
import unittest
from pathlib import Path
from unittest.mock import MagicMock, Mock, patch


ROOT = Path(__file__).resolve().parent
SPEC = importlib.util.spec_from_file_location("manifest_checks", ROOT / "Test-Manifests.py")
CHECKS = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(CHECKS)


class LocalPathStorageTests(unittest.TestCase):
    """从真实清单构造回归场景，避免仅检查不存在业务约束的空模板。"""

    def setUp(self):
        """读取本地 MySQL 和网关清单，不执行其中的命令。"""
        self.mysql = next(doc for doc in CHECKS.load_documents(ROOT / "10-mysql.yaml") if doc["kind"] == "StatefulSet")
        self.gateway = next(doc for doc in CHECKS.load_documents(ROOT / "22-vw-gateway.yaml") if doc["kind"] == "Deployment")

    def test_current_manifests_use_local_path_storage(self):
        """当前所有清单及可选 MongoDB 满足 PVC 声明、引用和挂载约束。"""
        resources = CHECKS.load_documents(ROOT / "kustomization.yaml")[0]["resources"] + ["90-mongodb.yaml", "91-mongodb-init.yaml"]
        documents = [doc for resource in resources for doc in CHECKS.load_documents(ROOT / resource)]
        CHECKS.validate_storage_references(documents)
        for resource in resources:
            for document in CHECKS.load_documents(ROOT / resource):
                with self.subTest(resource=resource, name=document["metadata"]["name"]):
                    CHECKS.validate_local_storage(document)

    def test_rejects_cluster_storage_resources(self):
        """使用已有 local-path，不由项目重定义 StorageClass 或静态 PV。"""
        for kind in ("StorageClass", "PersistentVolume"):
            with self.subTest(kind=kind), self.assertRaisesRegex(ValueError, "Unexpected storage administration"):
                CHECKS.validate_local_storage({"kind": kind, "metadata": {"name": "old-storage"}})

    def test_all_workloads_prefer_worker_without_pinning(self):
        """默认及可选工作负载均优先选择带偏好标签的节点，保留其他 heavy 节点资格。"""
        for path in ROOT.glob("*.yaml"):
            if path.name == "kustomization.yaml":
                continue
            for document in CHECKS.load_documents(path):
                with self.subTest(path=path.name, name=document["metadata"]["name"]):
                    CHECKS.validate_worker_placement(document)

    def test_rejects_pinning_and_changed_worker_preference(self):
        """拒绝固定节点、额外硬亲和、缺失偏好及将偏好绑定到主机名。"""
        for scenario in ("node_name", "node_selector", "required_affinity", "missing", "hostname", "wrong_label"):
            document = copy.deepcopy(self.mysql)
            pod = document["spec"]["template"]["spec"]
            affinity = pod["affinity"]["nodeAffinity"]
            if scenario == "node_name":
                pod["nodeName"] = "example-worker"
            elif scenario == "node_selector":
                pod["nodeSelector"]["kubernetes.io/hostname"] = "example-worker"
            elif scenario == "required_affinity":
                affinity["requiredDuringSchedulingIgnoredDuringExecution"] = {"nodeSelectorTerms": []}
            elif scenario == "missing":
                del pod["affinity"]
            elif scenario == "hostname":
                affinity["preferredDuringSchedulingIgnoredDuringExecution"][0]["preference"]["matchExpressions"][0]["key"] = "kubernetes.io/hostname"
            else:
                affinity["preferredDuringSchedulingIgnoredDuringExecution"][0]["preference"]["matchExpressions"][0]["values"] = ["false"]
            with self.subTest(scenario=scenario), self.assertRaises(ValueError):
                CHECKS.validate_worker_placement(document)

    def test_rejects_volume_claim_templates(self):
        """PVC 使用独立资源，禁止改为会生成另一组名称的声明模板。"""
        self.mysql["spec"]["volumeClaimTemplates"] = []
        with self.assertRaisesRegex(ValueError, "Use explicit PVC resources"):
            CHECKS.validate_local_storage(self.mysql)

    def test_rejects_ephemeral_hostpath_and_csi_sources(self):
        """拒绝回退 emptyDir 或直接挂载 hostPath/CSI 绕过 PVC 管理。"""
        for source in ("emptyDir", "hostPath", "csi"):
            document = copy.deepcopy(self.mysql)
            document["spec"]["template"]["spec"]["volumes"] = [{"name": "data", source: {}}]
            with self.subTest(source=source), self.assertRaisesRegex(ValueError, "Non-PVC storage source"):
                CHECKS.validate_local_storage(document)

    def test_rejects_wrong_pvc_contract(self):
        """拒绝其他存储类、RWX、缺失容量或静态绑定，防止意外回到旧方案。"""
        original = next(doc for doc in CHECKS.load_documents(ROOT / "10-mysql.yaml") if doc["kind"] == "PersistentVolumeClaim")
        for scenario in ("storage_class", "access_mode", "size", "pin", "block"):
            document = copy.deepcopy(original)
            spec = document["spec"]
            if scenario == "storage_class":
                spec["storageClassName"] = "videoweb-longhorn"
            elif scenario == "access_mode":
                spec["accessModes"] = ["ReadWriteMany"]
            elif scenario == "size":
                del spec["resources"]
            elif scenario == "pin":
                spec["volumeName"] = "old-volume"
            else:
                spec["volumeMode"] = "Block"
            with self.subTest(scenario=scenario), self.assertRaises(ValueError):
                CHECKS.validate_local_storage(document)

    def test_rejects_missing_or_foreign_pvc(self):
        """引用必须能在同命名空间找到，不能因名称相同而误认其他命名空间的卷。"""
        documents = CHECKS.load_documents(ROOT / "10-mysql.yaml")
        for foreign in (False, True):
            candidate = copy.deepcopy(documents)
            claim = next(doc for doc in candidate if doc["kind"] == "PersistentVolumeClaim")
            if foreign:
                claim["metadata"]["namespace"] = "another-project"
            else:
                candidate.remove(claim)
            with self.subTest(foreign=foreign), self.assertRaises(ValueError):
                CHECKS.validate_storage_references(candidate)

    def test_rejects_changed_claim_reference(self):
        """服务媒体卷不得误接到另一个服务的卷，临时卷不能只读。"""
        for scenario in ("shared", "read_only"):
            document = copy.deepcopy(self.gateway)
            volume = next(v for v in document["spec"]["template"]["spec"]["volumes"] if v["name"] == "resources")
            if scenario == "shared":
                volume["persistentVolumeClaim"]["claimName"] = "vw-video-resources"
            else:
                volume["persistentVolumeClaim"]["readOnly"] = True
            with self.subTest(scenario=scenario), self.assertRaises(ValueError):
                CHECKS.validate_local_storage(document)

    def test_rejects_unreferenced_claim_and_rolling_updates(self):
        """防止孤立声明，以及两个 Pod 在更新时同时写同一个本地卷。"""
        documents = CHECKS.load_documents(ROOT / "10-mysql.yaml")
        extra = copy.deepcopy(next(doc for doc in documents if doc["kind"] == "PersistentVolumeClaim"))
        extra["metadata"]["name"] = "unused-data"
        with self.assertRaisesRegex(ValueError, "Unused PVC"):
            CHECKS.validate_storage_references(documents + [extra])
        self.gateway["spec"]["strategy"]["type"] = "RollingUpdate"
        with self.assertRaisesRegex(ValueError, "PVC deployment strategy"):
            CHECKS.validate_local_storage(self.gateway)

    def test_rejects_missing_database_volume(self):
        """数据卷缺失时失败，避免数据库静默写入容器可写层。"""
        pod = self.mysql["spec"]["template"]["spec"]
        pod["volumes"] = [volume for volume in pod["volumes"] if volume["name"] != "data"]
        with self.assertRaisesRegex(ValueError, "Missing or changed PVC"):
            CHECKS.validate_local_storage(self.mysql)

    def test_rejects_missing_media_volume(self):
        """网关资源目录必须显式使用稳定名称的独立 PVC。"""
        pod = self.gateway["spec"]["template"]["spec"]
        pod["volumes"] = [volume for volume in pod["volumes"] if volume["name"] != "resources"]
        with self.assertRaisesRegex(ValueError, "Missing or changed PVC"):
            CHECKS.validate_local_storage(self.gateway)

    def test_rejects_unmounted_data_volume(self):
        """只声明而不挂载数据卷不能算完成持久化。"""
        container = self.mysql["spec"]["template"]["spec"]["containers"][0]
        container["volumeMounts"] = [mount for mount in container["volumeMounts"] if mount["name"] != "data"]
        with self.assertRaisesRegex(ValueError, "Unmounted PVC"):
            CHECKS.validate_local_storage(self.mysql)

    def test_rejects_multiple_replicas(self):
        """单节点方案拒绝增加 StatefulSet 或业务 Deployment 副本。"""
        for document in (self.mysql, self.gateway):
            document["spec"]["replicas"] = 2
            with self.subTest(kind=document["kind"]), self.assertRaisesRegex(ValueError, "Single-node replicas"):
                CHECKS.validate_local_storage(document)

    def test_single_node_protocol_contracts(self):
        """Redis 保留 Cluster 协议且只分配一个节点。"""
        redis = next(doc for doc in CHECKS.load_documents(ROOT / "11-redis.yaml") if doc["kind"] == "StatefulSet")
        command = redis["spec"]["template"]["spec"]["containers"][0]["command"][2]
        self.assertIn("--cluster-enabled yes", command)
        init = CHECKS.load_documents(ROOT / "12-redis-init.yaml")[0]
        self.assertEqual(init["metadata"]["name"], "redis-single-init")
        script = init["spec"]["template"]["spec"]["containers"][0]["command"][2]
        self.assertIn("CLUSTER ADDSLOTSRANGE 0 16383", script)
        self.assertIn("cluster_known_nodes:1", script)
        self.assertNotIn("--cluster create", script)
        self.assertNotIn("CLUSTER RESET", script.upper())

    def test_default_deployment_does_not_require_mongodb(self):
        """默认部署及业务配置不依赖 MongoDB，可选清单仍保留供单独使用。"""
        resources = CHECKS.load_documents(ROOT / "kustomization.yaml")[0]["resources"]
        self.assertNotIn("90-mongodb.yaml", resources)
        self.assertNotIn("91-mongodb-init.yaml", resources)
        for name in ("vw_user", "vw_video"):
            config = CHECKS.load_documents(ROOT / "config" / CHECKS.APP_CONFIG_FILES[name])[0]
            self.assertNotIn("mongo", config["data"])

    def test_mysql_resources_and_clients_use_project_namespace(self):
        """项目实例、初始化配置、凭据和客户端均归属 videoweb，不引用共享 MySQL。"""
        documents = CHECKS.load_documents(ROOT / "10-mysql.yaml")
        self.assertEqual(
            {(doc["kind"], doc["metadata"]["name"]) for doc in documents},
            {("Service", "mysql"),
             ("Service", "mysql-headless"), ("StatefulSet", "mysql"),
             ("PersistentVolumeClaim", "mysql-data")},
        )
        for document in documents:
            self.assertEqual(document["metadata"]["namespace"], "videoweb")
        secret = next(doc for doc in CHECKS.load_documents(ROOT / "01-secrets.example.yaml") if doc["metadata"]["name"] == "mysql-auth")
        self.assertEqual(secret["metadata"]["namespace"], "videoweb")
        self.assertEqual(set(secret["stringData"]), {"root-password", "app-password", "dtm-password"})
        pod = self.mysql["spec"]["template"]["spec"]
        self.assertEqual(self.mysql["spec"]["serviceName"], "mysql-headless")
        bootstrap = next(volume for volume in pod["volumes"] if volume["name"] == "bootstrap")
        self.assertEqual(bootstrap["configMap"]["name"], "mysql-bootstrap")
        schema_sql = next(volume for volume in pod["volumes"] if volume["name"] == "schema-sql")
        self.assertEqual(schema_sql["configMap"]["name"], "mysql-schema-sql")
        mounts = {mount["name"]: mount for mount in pod["containers"][0]["volumeMounts"]}
        for name, path in (("bootstrap", "/docker-entrypoint-initdb.d"), ("schema-sql", "/bootstrap")):
            self.assertEqual(mounts[name]["mountPath"], path)
            self.assertTrue(mounts[name]["readOnly"])
        for env in pod["containers"][0]["env"]:
            self.assertEqual(env["valueFrom"]["secretKeyRef"]["name"], "mysql-auth")
        for name in ("vw_user", "vw_video"):
            config = CHECKS.load_documents(ROOT / "config" / CHECKS.APP_CONFIG_FILES[name])[0]
            self.assertEqual(config["data"]["mysql"]["host"], "mysql.videoweb.svc.cluster.local")
        # 迁入后的 MySQL 与业务 Pod 共用项目标签，命中现有同命名空间入站规则。
        policy = next(doc for doc in CHECKS.load_documents(ROOT / "02-network-policy.yaml") if doc["metadata"]["name"] == "videoweb-internal")
        labels = self.mysql["spec"]["template"]["metadata"]["labels"]
        for key, value in policy["spec"]["podSelector"]["matchLabels"].items():
            self.assertEqual(labels[key], value)
        self.assertIn(
            {"podSelector": {"matchLabels": {"app.kubernetes.io/part-of": "videoweb"}}},
            policy["spec"]["ingress"][0]["from"],
        )

    def test_mysql_and_rabbitmq_start_as_the_image_service_user(self):
        """在渲染后的工作负载中固定服务用户，避免运行镜像的 root 身份切换流程。"""
        output = CHECKS.run_check(["kubectl", "kustomize", str(ROOT)])
        documents = CHECKS.yaml.load_all(output, Loader=CHECKS.UniqueKeyLoader)
        states = {
            doc["metadata"]["name"]: doc["spec"]["template"]["spec"]
            for doc in documents if doc["kind"] == "StatefulSet"
        }
        for name, claim in (("mysql", "mysql-data"), ("rabbitmq", "rabbitmq-data")):
            pod = states[name]
            context = pod["containers"][0]["securityContext"]
            self.assertTrue(context["runAsNonRoot"])
            self.assertEqual((context["runAsUser"], context["runAsGroup"]), (999, 999))
            self.assertEqual(
                next(v for v in pod["volumes"] if v["name"] == "data")["persistentVolumeClaim"]["claimName"],
                claim,
            )

    def test_nacos_job_blocks_only_backend_startup(self):
        """四个后端必须等待配置完成，发布者和 Nacos 自身须能独立启动。"""
        output = CHECKS.run_check(["kubectl", "kustomize", str(ROOT)])
        docs = list(CHECKS.yaml.load_all(output, Loader=CHECKS.UniqueKeyLoader))
        # 单份 YAML 部署和整套渲染都必须包含相同的等待逻辑。
        for path in ("20-vw-user.yaml", "21-vw-video.yaml", "22-vw-gateway.yaml", "23-async-service.yaml"):
            source = next(d for d in CHECKS.load_documents(ROOT / path) if d["kind"] == "Deployment")
            pod = source["spec"]["template"]["spec"]
            self.assertEqual(pod["initContainers"][0]["name"], "wait-for-nacos-config", path)
            self.assertEqual(pod["serviceAccountName"], "nacos-config-reader", path)
        waiting = set()
        wait_scripts = set()
        for doc in docs:
            if doc["kind"] not in ("Deployment", "StatefulSet", "Job"):
                continue
            pod = doc["spec"]["template"]["spec"]
            readers = [c for c in pod.get("initContainers", []) if c["name"] == "wait-for-nacos-config"]
            if readers:
                waiting.add(doc["metadata"]["name"])
                self.assertEqual(pod["serviceAccountName"], "nacos-config-reader")
                self.assertEqual(len(readers), 1)
                self.assertIn("job-status", [v["name"] for v in pod["volumes"]])
                wait_scripts.add(readers[0]["args"][0])
                credentials = {entry["name"]: entry["valueFrom"]["secretKeyRef"] for entry in readers[0]["env"]}
                self.assertEqual(credentials, {
                    "NACOS_USERNAME": {"name": "nacos-auth", "key": "username"},
                    "NACOS_PASSWORD": {"name": "nacos-auth", "key": "password"},
                })
        self.assertEqual(waiting, {"vw-user", "vw-video", "vw-gateway", "async-service"})
        self.assertEqual(len(wait_scripts), 1)
        job = next(d for d in docs if d["kind"] == "Job" and d["metadata"]["name"] == "nacos-config-init")
        for name in ("nacos-config-init", "redis-single-init", "kibana-auth-init"):
            init_job = next(d for d in docs if d["kind"] == "Job" and d["metadata"]["name"] == name)
            self.assertEqual(init_job["spec"]["ttlSecondsAfterFinished"], 3600)
        role = next(d for d in docs if d["kind"] == "Role" and d["metadata"]["name"] == "nacos-config-reader")
        self.assertEqual(role["rules"], [{
            "apiGroups": ["batch"], "resources": ["jobs"], "verbs": ["get"],
            "resourceNames": [job["metadata"]["name"]],
        }])

    def test_nacos_job_bootstraps_admin_before_login(self):
        """空库必须先初始化管理员，已有管理员与自定义账号直接登录。"""
        job = CHECKS.load_documents(ROOT / "13-nacos-init.yaml")[0]
        script = job["spec"]["template"]["spec"]["containers"][0]["args"][0]
        for username, needs_admin in (("nacos", True), ("nacos", False), ("videoweb", False)):
            with self.subTest(username=username, needs_admin=needs_admin):
                scope = {"__name__": "nacos_init_test"}
                exec(compile(script, "13-nacos-init.yaml", "exec"), scope)
                initialized = not needs_admin
                calls = []

                def request(path, *, form=None):
                    nonlocal initialized
                    calls.append(path.rsplit("/", 1)[-1])
                    if path == "/v1/console/server/state":
                        return 200, {"auth_admin_request": str(not initialized).lower()}
                    if path == "/v1/auth/users/admin":
                        self.assertFalse(initialized)
                        self.assertEqual(form, {"password": "test-password"})
                        initialized = True
                        return 200, {"username": "nacos"}
                    self.assertEqual(path, "/v1/auth/users/login")
                    self.assertEqual(form, {"username": username, "password": "test-password"})
                    if not initialized:
                        raise OSError("HTTP 500")
                    return 200, {"accessToken": "test-token"}

                scope["request"] = request
                with patch.dict(os.environ, NACOS_USERNAME=username, NACOS_PASSWORD="test-password"):
                    self.assertEqual(scope["login"](), "test-token")
                expected = ["state"] if username == "nacos" else []
                if needs_admin:
                    expected.append("admin")
                self.assertEqual(calls, expected + ["login"])

    def test_nacos_job_waits_for_published_config(self):
        """发布后的短暂缺失应等待缓存更新，真实内容差异仍交由调用者检查。"""
        job = CHECKS.load_documents(ROOT / "13-nacos-init.yaml")[0]
        script = job["spec"]["template"]["spec"]["containers"][0]["args"][0]
        scope = {"__name__": "nacos_init_test"}
        exec(compile(script, "13-nacos-init.yaml", "exec"), scope)
        params = {"dataId": "vw_user.yaml", "group": "VIDEOWEB_CONFIG"}
        for responses, expected, sleeps in (
            ([None, None, "expected\n"], "expected\n", 2),
            (["expected\n"], "expected\n", 0),
            (["different\n"], "different\n", 0),
        ):
            with self.subTest(responses=responses):
                reader = Mock(side_effect=responses)
                scope["read_config"] = reader
                with patch.object(scope["time"], "sleep") as sleep:
                    self.assertEqual(scope["read_published_config"](params), expected)
                self.assertEqual(sleep.call_count, sleeps)
                self.assertEqual(reader.call_count, len(responses))
                reader.assert_called_with(params)

        scope["read_config"] = Mock(return_value=None)
        with patch.object(scope["time"], "sleep") as sleep:
            with self.assertRaises(OSError):
                scope["read_published_config"](params)
        self.assertEqual(scope["read_config"].call_count, 10)
        self.assertEqual(sleep.call_count, 9)

    def test_nacos_wait_requires_all_configs_after_job_cleanup(self):
        """Job 已清理时须能认证并读取全部配置，缺失或异常响应继续等待。"""
        deployment = CHECKS.load_documents(ROOT / "23-async-service.yaml")[0]
        script = deployment["spec"]["template"]["spec"]["initContainers"][0]["args"][0]
        scope = {}
        exec(compile(script.split('auth = Path(')[0], "nacos_wait", "exec"), scope)
        login = (200, {"accessToken": "test-token"})
        config = (200, {"code": 0, "data": "config: {}\n"})
        cases = [([login] + [config] * 4, True), ([(403, {})], False)]
        for bad in ((404, {"code": 20004}), (200, {"code": 0, "data": ""}),
                    (200, {"code": 0, "data": None}), (200, {"code": 123}), (500, {})):
            cases.append(([login] + [config] * 3 + [bad], False))
        for replies, expected in cases:
            with self.subTest(replies=replies):
                request = Mock(side_effect=replies)
                scope["nacos_request"] = request
                with patch.dict(os.environ, NACOS_USERNAME="test-user", NACOS_PASSWORD="test-password"):
                    self.assertEqual(scope["configs_available"](), expected)
                if expected:
                    self.assertEqual([call.args[1]["dataId"] for call in request.call_args_list[1:]],
                                     [name + ".yaml" for name in ("vw_user", "vw_video", "vw_gateway", "async_service")])

    def test_nacos_wait_observes_job_state_before_fallback(self):
        """存在的运行中或失败 Job 不走配置兜底，仅 404 验证远程配置。"""
        deployment = CHECKS.load_documents(ROOT / "23-async-service.yaml")[0]
        script = deployment["spec"]["template"]["spec"]["initContainers"][0]["args"][0]
        prefix, waiter = script.split('auth = Path(', 1)
        for status, state, available, outcome in (
            (200, "Complete", False, "ready"), (200, "Failed", True, "failed"),
            (200, "", True, "waiting"), (404, "", True, "ready"),
            (404, "", False, "waiting"), (403, "", True, "failed"),
        ):
            with self.subTest(status=status, state=state, available=available):
                scope = {}
                exec(compile(prefix, "nacos_wait", "exec"), scope)
                response = Mock(status=status)
                response.read.return_value = json.dumps({"status": {"conditions": [
                    {"type": state, "status": "True"},
                ]}}).encode()
                connection = Mock()
                connection.getresponse.return_value = response
                scope["HTTPSConnection"] = Mock(return_value=connection)
                scope["Path"] = MagicMock()
                scope["configs_available"] = Mock(return_value=available)
                with patch.object(scope["ssl"], "create_default_context"), \
                        patch.object(scope["time"], "sleep", side_effect=RuntimeError("waiting")):
                    if outcome == "ready":
                        exec('auth = Path(' + waiter, scope)
                    else:
                        error = SystemExit if outcome == "failed" else RuntimeError
                        with self.assertRaises(error):
                            exec('auth = Path(' + waiter, scope)
                self.assertEqual(scope["configs_available"].call_count, int(status == 404))
                connection.close.assert_called_once()

    def test_default_http_only_exposes_frontend(self):
        """临时明文入口只有一个外部端口，且不代理或获准访问管理后端。"""
        output = CHECKS.run_check(["kubectl", "kustomize", str(ROOT)])
        resources = {
            (doc["kind"], doc["metadata"]["name"]): doc
            for doc in CHECKS.yaml.load_all(output, Loader=CHECKS.UniqueKeyLoader)
        }
        public_services = [
            name for (kind, name), doc in resources.items()
            if kind == "Service" and (
                doc["spec"].get("type", "ClusterIP") != "ClusterIP" or doc["spec"].get("externalIPs")
            )
        ]
        self.assertEqual(public_services, ["videoweb-nginx"])

        service = resources[("Service", "videoweb-nginx")]["spec"]
        self.assertEqual(service["externalTrafficPolicy"], "Cluster")
        self.assertEqual(service["ports"], [{"name": "http", "port": 80, "targetPort": "http", "nodePort": 30081}])
        pod = resources[("Deployment", "videoweb-nginx")]["spec"]["template"]["spec"]
        self.assertFalse(any("secret" in volume for volume in pod["volumes"]))
        config_name = next(volume["configMap"]["name"] for volume in pod["volumes"] if "configMap" in volume)
        config = resources[("ConfigMap", config_name)]["data"]["nginx.conf"]
        self.assertEqual(
            re.findall(r"(?m)^\s*proxy_pass\s+([^;]+);", config),
            ["http://vw-frontend.videoweb.svc.cluster.local:80"],
        )
        for service_name in ("kibana",):
            policy = resources[("NetworkPolicy", f"videoweb-{service_name}-from-nginx")]
            self.assertEqual(policy["spec"]["ingress"], [])

    def test_mysql_bootstrap_matches_application_database(self):
        """初始化与两个服务共用 videoweb，并单独保留 DTM 屏障库授权。"""
        script = (ROOT / "mysql-init" / "01-databases.sh").read_text(encoding="utf-8")
        for database in ("videoweb", "dtm_barrier"):
            self.assertIn(f"CREATE DATABASE IF NOT EXISTS {database} CHARACTER SET utf8mb4;", script)
            self.assertIn(f"GRANT ALL ON {database}.* TO 'videoweb'@'%';", script)
        for database in ("vw_user", "vw_video"):
            self.assertNotIn(f"CREATE DATABASE IF NOT EXISTS {database} ", script)
            self.assertNotIn(f"GRANT ALL ON {database}.*", script)
        configs = [CHECKS.load_documents(ROOT / "config" / CHECKS.APP_CONFIG_FILES[name])[0] for name in ("vw_user", "vw_video")]

        for config in configs:
            self.assertEqual(config["data"]["mysql"]["database"], "videoweb")
        self.assertEqual(configs[0]["data"]["mysql"], configs[1]["data"]["mysql"])


if __name__ == "__main__":
    unittest.main()
