#!/bin/sh
# 只在官方镜像首次初始化空数据目录时创建项目库和应用账号。
set -eu
case "$MYSQL_APP_PASSWORD" in *[!a-zA-Z0-9_-]*|"") echo "Use an alphanumeric MYSQL_APP_PASSWORD" >&2; exit 1;; esac
MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql -uroot <<SQL
CREATE DATABASE IF NOT EXISTS videoweb CHARACTER SET utf8mb4;
CREATE DATABASE IF NOT EXISTS dtm_barrier CHARACTER SET utf8mb4;
CREATE USER IF NOT EXISTS 'videoweb'@'%' IDENTIFIED BY '${MYSQL_APP_PASSWORD}';
GRANT ALL ON videoweb.* TO 'videoweb'@'%';
GRANT ALL ON dtm_barrier.* TO 'videoweb'@'%';
SQL
