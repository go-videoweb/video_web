#!/bin/sh
# 首次启动时依次初始化屏障库和协调库，也支持单独补建协调库。
(
    set -eu

    # MySQL 入口可能 source 本脚本并继承 mysqld 的参数，使用环境变量选择模式。
    mode=${DTM_INIT_MODE:-all}
    case "$mode" in
        all|coordinator-only) ;;
        *)
            printf 'Invalid DTM_INIT_MODE: %s\n' "$mode" >&2
            exit 1
            ;;
    esac

    : "${MYSQL_ROOT_PASSWORD:?MYSQL_ROOT_PASSWORD must be set}"
    case "${MYSQL_DTM_PASSWORD:-}" in
        *[!a-zA-Z0-9_-]*|"")
            echo 'MYSQL_DTM_PASSWORD must use letters, digits, underscores or hyphens' >&2
            exit 1
            ;;
    esac

    # 导入前确认 SQL 文件可用，避免在两个库之间中途失败。
    require_sql_file() {
        if [ ! -r "$1" ] || [ ! -s "$1" ]; then
            printf 'Missing, unreadable or empty initialization SQL: %s\n' "$1" >&2
            exit 1
        fi
    }

    coordinator_sql=/bootstrap/dtm_init.sql
    require_sql_file "$coordinator_sql"
    export MYSQL_PWD="$MYSQL_ROOT_PASSWORD"

    if [ "$mode" = all ]; then
        barrier_sql=/bootstrap/dtm_barrier_init.sql
        require_sql_file "$barrier_sql"
        # 屏障 SQL 只导入空库，保留已有的屏障记录。
        table_count=$(mysql --protocol=socket --user=root --database=dtm_barrier \
            --batch --skip-column-names \
            --execute='SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE();')
        if [ "$table_count" != 0 ]; then
            printf 'Refusing initialization: database dtm_barrier is not empty.\n' >&2
            exit 1
        fi

        mysql --protocol=socket --user=root --default-character-set=utf8mb4 \
            --database=dtm_barrier < "$barrier_sql"
        printf 'Schema initialization completed: dtm_barrier\n'
    fi

    mysql --protocol=socket --user=root \
        --execute='CREATE DATABASE IF NOT EXISTS dtm CHARACTER SET utf8mb4;'
    mysql --protocol=socket --user=root --default-character-set=utf8mb4 \
        --database=dtm < "$coordinator_sql"
    mysql --protocol=socket --user=root <<SQL
CREATE USER IF NOT EXISTS 'dtm'@'%' IDENTIFIED BY '${MYSQL_DTM_PASSWORD}';
GRANT SELECT, INSERT, UPDATE, DELETE ON dtm.* TO 'dtm'@'%';
SQL
    printf 'Schema initialization completed: dtm\n'
)
