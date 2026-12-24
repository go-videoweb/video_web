#!/bin/sh
# 官方 MySQL entrypoint 在首次初始化空数据目录时，按文件名顺序执行本脚本。
# 前置：01-databases.sh 已创建 videoweb 库；SQL 只读挂载到以下路径。
# 使用子 shell，兼容 entrypoint 对非可执行 .sh 的 source 调用，不泄漏临时变量。
(
    set -eu
    sql_file=/bootstrap/videoweb_init.sql
    database=videoweb

    : "${MYSQL_ROOT_PASSWORD:?MYSQL_ROOT_PASSWORD must be set}"
    if [ ! -r "$sql_file" ] || [ ! -s "$sql_file" ]; then
        printf 'Missing, unreadable or empty initialization SQL: %s\n' "$sql_file" >&2
        exit 1
    fi

    # 只接受空库，避免在首次建表失败后对部分已创建的表重复执行。
    # 不设置 --force，SQL 错误立即使初始化失败；不记录密码或 SQL 内容。
    table_count=$(MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql \
        --protocol=socket --user=root --database="$database" \
        --batch --skip-column-names \
        --execute="SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE();")
    if [ "$table_count" != "0" ]; then
        printf 'Refusing initialization: database %s is not empty.\n' "$database" >&2
        exit 1
    fi

    printf 'Initializing schema: %s\n' "$database"
    MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql \
        --protocol=socket --user=root --default-character-set=utf8mb4 \
        --database="$database" < "$sql_file"
    printf 'Schema initialization completed: %s\n' "$database"
)
