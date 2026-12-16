"""验证学习环境的临时存储约束，不调用 kubectl 或连接外部服务。"""

import copy
import importlib.util
import unittest
from pathlib import Path


ROOT = Path(__file__).resolve().parent
SPEC = importlib.util.spec_from_file_location("manifest_checks", ROOT / "Test-Manifests.py")
CHECKS = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(CHECKS)


class EphemeralStorageTests(unittest.TestCase):
    """从真实清单构造回归场景，避免仅检查不存在业务约束的空模板。"""

    def setUp(self):
        """读取本地 MySQL 和网关清单，不执行其中的命令。"""
        self.mysql = next(doc for doc in CHECKS.load_documents(ROOT / "10-mysql.yaml") if doc["kind"] == "StatefulSet")
        self.gateway = next(doc for doc in CHECKS.load_documents(ROOT / "22-vw-gateway.yaml") if doc["kind"] == "Deployment")

    def test_current_manifests_use_ephemeral_storage(self):
        """当前所有清单满足约束，包括数据目录挂载和 Secret/ConfigMap。"""
        resources = CHECKS.load_documents(ROOT / "kustomization.yaml")[0]["resources"]
        for resource in resources:
            for document in CHECKS.load_documents(ROOT / resource):
                with self.subTest(resource=resource, name=document["metadata"]["name"]):
                    CHECKS.validate_ephemeral_storage(document)

    def test_rejects_persistent_storage_resources(self):
        """拒绝在聚合清单中重新引入 StorageClass、PV 或 PVC。"""
        for kind in ("StorageClass", "PersistentVolume", "PersistentVolumeClaim"):
            with self.subTest(kind=kind), self.assertRaisesRegex(ValueError, "Persistent storage resource"):
                CHECKS.validate_ephemeral_storage({"kind": kind, "metadata": {"name": "old-storage"}})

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
        """拒绝 StatefulSet 重新创建声明模板，即使模板列表为空。"""
        self.mysql["spec"]["volumeClaimTemplates"] = []
        with self.assertRaisesRegex(ValueError, "Persistent claim templates"):
            CHECKS.validate_ephemeral_storage(self.mysql)

    def test_rejects_pvc_hostpath_and_csi_sources(self):
        """拒绝 PVC、hostPath 和 CSI，不能绕过 Pod 局部存储边界。"""
        for source in ("persistentVolumeClaim", "hostPath", "csi"):
            document = copy.deepcopy(self.mysql)
            document["spec"]["template"]["spec"]["volumes"] = [{"name": "data", source: {}}]
            with self.subTest(source=source), self.assertRaisesRegex(ValueError, "Non-ephemeral volume"):
                CHECKS.validate_ephemeral_storage(document)

    def test_rejects_memory_backed_data(self):
        """数据库卷必须使用磁盘型 emptyDir，不能意外改为占用内存的 tmpfs。"""
        volumes = self.mysql["spec"]["template"]["spec"]["volumes"]
        next(volume for volume in volumes if volume["name"] == "data")["emptyDir"]["medium"] = "Memory"
        with self.assertRaisesRegex(ValueError, "Memory-backed volume"):
            CHECKS.validate_ephemeral_storage(self.mysql)

    def test_rejects_missing_database_volume(self):
        """数据卷缺失时失败，避免数据库静默写入容器可写层。"""
        pod = self.mysql["spec"]["template"]["spec"]
        pod["volumes"] = [volume for volume in pod["volumes"] if volume["name"] != "data"]
        with self.assertRaisesRegex(ValueError, "Missing data emptyDir"):
            CHECKS.validate_ephemeral_storage(self.mysql)

    def test_rejects_missing_media_volume(self):
        """网关资源目录也必须显式使用本 Pod 的 emptyDir。"""
        pod = self.gateway["spec"]["template"]["spec"]
        pod["volumes"] = [volume for volume in pod["volumes"] if volume["name"] != "resources"]
        with self.assertRaisesRegex(ValueError, "Missing data emptyDir"):
            CHECKS.validate_ephemeral_storage(self.gateway)

    def test_rejects_unmounted_data_volume(self):
        """只声明而不挂载数据卷不能算完成存储切换。"""
        container = self.mysql["spec"]["template"]["spec"]["containers"][0]
        container["volumeMounts"] = [mount for mount in container["volumeMounts"] if mount["name"] != "data"]
        with self.assertRaisesRegex(ValueError, "Unmounted data emptyDir"):
            CHECKS.validate_ephemeral_storage(self.mysql)

    def test_rejects_multiple_replicas(self):
        """单节点方案拒绝增加 StatefulSet 或业务 Deployment 副本。"""
        for document in (self.mysql, self.gateway):
            document["spec"]["replicas"] = 2
            with self.subTest(kind=document["kind"]), self.assertRaisesRegex(ValueError, "Single-node replicas"):
                CHECKS.validate_ephemeral_storage(document)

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
            {("ConfigMap", "mysql-bootstrap"), ("Service", "mysql"),
             ("Service", "mysql-headless"), ("StatefulSet", "mysql")},
        )
        for document in documents:
            self.assertEqual(document["metadata"]["namespace"], "videoweb")
        secret = next(doc for doc in CHECKS.load_documents(ROOT / "01-secrets.example.yaml") if doc["metadata"]["name"] == "mysql-auth")
        self.assertEqual(secret["metadata"]["namespace"], "videoweb")
        self.assertEqual(set(secret["stringData"]), {"root-password", "app-password"})
        pod = self.mysql["spec"]["template"]["spec"]
        self.assertEqual(self.mysql["spec"]["serviceName"], "mysql-headless")
        bootstrap = next(volume for volume in pod["volumes"] if volume["name"] == "bootstrap")
        self.assertEqual(bootstrap["configMap"]["name"], "mysql-bootstrap")
        for env in pod["containers"][0]["env"]:
            self.assertEqual(env["valueFrom"]["secretKeyRef"]["name"], "mysql-auth")
        for name in ("vw_user", "vw_video"):
            config = CHECKS.load_documents(ROOT / "config" / CHECKS.APP_CONFIG_FILES[name])[0]
            self.assertEqual(config["data"]["mysql"]["host"], "mysql.videoweb.svc.cluster.local")
        # 迁入后的 MySQL 与业务 Pod 共用项目标签，命中现有同命名空间入站规则。
        policy = next(doc for doc in CHECKS.load_documents(ROOT / "02-network-policy.yaml") if doc["metadata"]["namespace"] == "videoweb")
        labels = self.mysql["spec"]["template"]["metadata"]["labels"]
        for key, value in policy["spec"]["podSelector"]["matchLabels"].items():
            self.assertEqual(labels[key], value)
        self.assertIn(
            {"podSelector": {"matchLabels": {"app.kubernetes.io/part-of": "videoweb"}}},
            policy["spec"]["ingress"][0]["from"],
        )

    def test_mysql_bootstrap_matches_application_database(self):
        """初始化与两个服务共用 videoweb，并单独保留 DTM 屏障库授权。"""
        bootstrap = next(doc for doc in CHECKS.load_documents(ROOT / "10-mysql.yaml") if doc["kind"] == "ConfigMap")
        script = bootstrap["data"]["01-databases.sh"]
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
