#!/bin/sh
# 在 01-databases.sh 和 02-videoweb.sh 之后导入 DTM 屏障表。
# 只用于新空库初始化，不用于覆盖恢复的屏障历史或升级现有表结构。
(
    set -eu
    sql_file=/bootstrap/dtm_barrier_init.sql
    database=dtm_barrier

    : "${MYSQL_ROOT_PASSWORD:?MYSQL_ROOT_PASSWORD must be set}"
    if [ ! -r "$sql_file" ] || [ ! -s "$sql_file" ]; then
        printf 'Missing, unreadable or empty initialization SQL: %s\n' "$sql_file" >&2
        exit 1
    fi

    # 只接受空库，保留已有表中的屏障记录和事务历史。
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
