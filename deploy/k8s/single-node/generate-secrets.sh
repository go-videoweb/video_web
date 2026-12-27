#!/usr/bin/env bash
# 为 VideoWeb 单节点部署生成一批 Kubernetes Secret 和 ES 证书。
set +x
set -euo pipefail
umask 077

# 脚本目录用于定位仓库内的配置模板，调用时可以从其他目录启动。
script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
# 读取此占位模板，决定生成哪些 Secret 以及文档顺序。
input_file=$script_dir/01-secrets.example.yaml
# 应用配置模板目录，可由 --config-dir 覆盖。
config_dir=$script_dir/config
# 整批 Secret 和证书的目标目录，可由 --output-dir 覆盖。
output_dir=$script_dir/local/generated-secrets
# 为 true 时只校验参数和模板并打印预览。
dry_run=false
# 跳过 SMTP 时保留 email 配置段，便于之后直接填写 SMTP 字段。
skip_smtp=false
# 记录当前进程创建的临时目录和目录锁，退出时只清理这两个路径。
stage_dir=''
lock_dir=''

# 中间件 Secret 中可由操作者覆盖的字段，格式为 Secret名/字段名。
auth_fields=(
    nacos-auth/identity-key nacos-auth/identity-value nacos-auth/token
    nacos-auth/username nacos-auth/password
    mysql-auth/root-password mysql-auth/app-password mysql-auth/dtm-password
    redis-auth/password
    rabbitmq-auth/password rabbitmq-auth/erlang-cookie
    elasticsearch-auth/elastic-password elasticsearch-auth/kibana-password
    elasticsearch-auth/kibana-encryption-key
)
# 本脚本支持的 Secret。实际生成顺序由模板决定。
secrets=(
    nacos-auth mysql-auth redis-auth rabbitmq-auth elasticsearch-auth elasticsearch-tls
    vw-user-config vw-video-config vw-gateway-config async-service-config
)
# 由邮件服务提供方分配的 SMTP 主机、登录账号和密码，没有默认值。
smtp_fields=(email.smtp_host email.smtp_username email.smtp_password)
# 随 elasticsearch-tls Secret 部署的 PEM 文件。CA 私钥 ca.key 只留在本地。
tls_files=(ca.crt tls.crt tls.key)
# ES 证书的 DNS SAN，覆盖本地探针、Kibana 的短服务名、集群内服务和 Pod 的访问地址。
es_names=(
    localhost elasticsearch elasticsearch.videoweb.svc
    elasticsearch.videoweb.svc.cluster.local
    elasticsearch-0.elasticsearch-headless.videoweb.svc.cluster.local
)

# 业务配置 Secret 名到 config/ 下的仓库模板文件名。
declare -A templates=(
    [vw-user-config]=20-vw_user.example.yaml
    [vw-video-config]=21-vw_video.example.yaml
    [vw-gateway-config]=22-vw_gateway.example.yaml
    [async-service-config]=23-async_service.example.yaml
)
# 按业务 Secret 记录字段绑定。每行依次是 config.yaml 字段路径、模板占位符和凭据来源。
declare -A bindings=(
    [vw-user-config]=$'registry.nacos.username CHANGE_ME_NACOS_USERNAME nacos-auth/username\nregistry.nacos.password CHANGE_ME_NACOS_PASSWORD nacos-auth/password\ndata.mysql.password CHANGE_ME_MYSQL_APP mysql-auth/app-password\ndata.redis_cluster.password CHANGE_ME_REDIS redis-auth/password\ndata.rabbit.password CHANGE_ME_RABBITMQ rabbitmq-auth/password'
    [vw-video-config]=$'registry.nacos.username CHANGE_ME_NACOS_USERNAME nacos-auth/username\nregistry.nacos.password CHANGE_ME_NACOS_PASSWORD nacos-auth/password\ndata.mysql.password CHANGE_ME_MYSQL_APP mysql-auth/app-password\ndata.redis_cluster.password CHANGE_ME_REDIS redis-auth/password'
    [vw-gateway-config]=$'registry.nacos.username CHANGE_ME_NACOS_USERNAME nacos-auth/username\nregistry.nacos.password CHANGE_ME_NACOS_PASSWORD nacos-auth/password\ndata.redis_cluster.password CHANGE_ME_REDIS redis-auth/password\njwt.secret CHANGE_ME_JWT_SECRET vw-gateway-config/jwt.secret\nemail.smtp_host CHANGE_ME_SMTP_HOST vw-gateway-config/email.smtp_host\nemail.smtp_username CHANGE_ME_SMTP_USER vw-gateway-config/email.smtp_username\nemail.smtp_password CHANGE_ME_SMTP_PASSWORD vw-gateway-config/email.smtp_password\nemail.smtp_servername CHANGE_ME_SMTP_HOST vw-gateway-config/email.smtp_servername'
    [async-service-config]=$'registry.nacos.username CHANGE_ME_NACOS_USERNAME nacos-auth/username\nregistry.nacos.password CHANGE_ME_NACOS_PASSWORD nacos-auth/password\nrabbit.password CHANGE_ME_RABBITMQ rabbitmq-auth/password'
)
# skippable、settable 分别保存可接受的 Secret 名和字段名，用于检查参数拼写。
declare -A skippable=() settable=()
# skipped 记录用户选择省略的 Secret。supplied 保存 --set 显式提供的字段值。
declare -A skipped=() supplied=()
# needed 保存本批需要取值的字段。values 保存解析后的最终值，供共享该凭据的配置共同使用。
declare -A needed=() values=()
# selected 按模板文档顺序保存支持的 Secret，included 用于快速判断凭据来源是否在模板中。
declare -a selected=()
declare -A included=()
# 只记录本次随机生成的字段名，用于成功后在交互终端显示一次。
declare -a generated=()

fail() {
    printf '错误：%s\n' "$*" >&2
    exit 1
}

# 对命令行和模板中的值使用同一种 YAML 字符串转义规则。
yaml_string() {
    local value=${1//\'/\'\'}
    printf "'%s'" "$value"
}

show_help() {
    printf '%s\n' \
        '用法：bash generate-secrets.sh [--dry-run] [--input-file FILE] [--config-dir DIR]' \
        '                            [--skip SECRET] [--skip-smtp] [--set SECRET/KEY=VALUE] [--output-dir DIR]' \
        '默认生成十份 Secret。生成网关配置时须提供 SMTP 参数，也可以用 --skip-smtp 保留待填写的邮件配置。' \
        'Nacos 账号和密码均默认为 nacos，可通过 --set nacos-auth/username=... 和 --set nacos-auth/password=... 覆盖。' \
        '--input-file 默认使用脚本目录的 01-secrets.example.yaml，可指定同格式的占位模板。MongoDB 示例不参与生成。' \
        '--config-dir 默认使用脚本同级的 config/。指定其他目录时，服务模板文件名保持一致。' \
        '可重复使用 --skip 和 --set。跳过中间件后，仍依赖它的应用配置需要显式提供已有密码。' \
        '输出目录必须尚不存在。--dry-run 仅预览字段、来源和文件路径。' \
        '可跳过的 Secret：'
    printf '  %s\n' "${secrets[@]}"
    printf '可指定的字段：\n'
    printf '  %s\n' "${auth_fields[@]}" vw-gateway-config/jwt.secret
    printf '  vw-gateway-config/%s\n' "${smtp_fields[@]}" email.smtp_servername
}

parse_args() {
    local item key value
    for item in "${secrets[@]}"; do skippable[$item]=1; done
    for item in "${auth_fields[@]}" vw-gateway-config/jwt.secret; do settable[$item]=1; done
    for item in "${smtp_fields[@]}" email.smtp_servername; do
        settable[vw-gateway-config/$item]=1
    done
    while (( $# )); do
        case $1 in
            --help|-h) show_help; exit 0 ;;
            --dry-run) dry_run=true; shift ;;
            --skip-smtp) skip_smtp=true; shift ;;
            --skip)
                (( $# >= 2 )) || fail '--skip 需要 Secret 名称'
                item=$2
                [[ $item =~ ^[a-z0-9-]+$ && ${skippable[$item]:-} ]] || fail '未知的 --skip Secret'
                skipped[$item]=1
                shift 2
                ;;
            --set)
                (( $# >= 2 )) || fail '--set 需要 SECRET/KEY=VALUE'
                [[ $2 == *=* ]] || fail '--set 需要 SECRET/KEY=VALUE'
                key=${2%%=*}
                value=${2#*=}
                # 先限制键的字符，再查询关联数组。错误信息只输出已识别的键。
                [[ $key =~ ^[a-z0-9-]+/[a-z0-9._-]+$ && ${settable[$key]:-} ]] ||
                    fail '未知的 --set 字段，请查看 --help'
                [[ ! ${supplied[$key]+set} ]] || fail "重复设置 $key"
                [[ $value =~ [^[:space:]] && ! $value =~ [[:cntrl:]] &&
                   $value != *$'\u0085'* && $value != *$'\u2028'* && $value != *$'\u2029'* &&
                   $value != CHANGE_ME_* ]] || fail "$key 需要有效的单行值"
                # 通用格式通过后，再检查 MySQL 初始化脚本和 Kibana 各自的字段约束。
                case $key in
                    mysql-auth/app-password|mysql-auth/dtm-password)
                        [[ $value =~ ^[a-zA-Z0-9_-]+$ ]] || fail "$key 只允许字母、数字、下划线和连字符"
                        ;;
                    elasticsearch-auth/kibana-encryption-key)
                        (( ${#value} >= 32 )) || fail "$key 至少需要 32 字符"
                        ;;
                esac
                supplied[$key]=$value
                shift 2
                ;;
            --output-dir)
                (( $# >= 2 )) && [[ -n $2 && $2 != --* ]] || fail '--output-dir 需要目录路径'
                output_dir=$2
                shift 2
                ;;
            --input-file)
                (( $# >= 2 )) && [[ -n $2 && $2 != --* ]] || fail '--input-file 需要模板路径'
                input_file=$2
                shift 2
                ;;
            --config-dir)
                (( $# >= 2 )) && [[ -n $2 && $2 != --* ]] || fail '--config-dir 需要服务配置模板目录'
                config_dir=$2
                shift 2
                ;;
            *) fail '未知参数，请查看 --help' ;;
        esac
    done
}

# 返回某个模板文档必须声明的 stringData 键。
template_keys() {
    local secret=$1 key
    if [[ $secret == mongodb-auth ]]; then
        printf '%s\n' root-password app-password keyfile
    elif [[ $secret == elasticsearch-tls ]]; then
        printf '%s\n' "${tls_files[@]}"
    elif [[ ${templates[$secret]+set} ]]; then
        printf '%s\n' config.yaml
    else
        for key in "${auth_fields[@]}"; do
            if [[ ${key%%/*} == "$secret" ]]; then printf '%s\n' "${key#*/}"; fi
        done
    fi
}

# 只读取 01-secrets.example.yaml 约定的结构。占位模板可以删减和重排整份文档。
# 用固定格式保持 Bash 入口无额外 YAML 解析依赖，诊断只报告模板路径和行号。
load_input_template() {
    local line secret='' key header=0 line_no=0
    local metadata='^metadata: \{name: ([a-z0-9-]+), namespace: videoweb\}$'
    local entry='^  ([a-z0-9.-]+): CHANGE_ME_[A-Z0-9_]+$'
    local -a lines=()
    local -A seen_secrets=() required=()
    input_file=$(realpath -ms -- "$input_file")
    [[ -f $input_file && -r $input_file ]] ||
        fail "无法读取 Secret 模板：$input_file。可通过 --input-file FILE 指定模板。"
    mapfile -t lines < "$input_file" || fail "无法读取 Secret 模板：$input_file"

    # 追加文档边界，让文件末尾和文档之间使用同一套完整性检查。
    for line in "${lines[@]}" '---'; do
        line_no=$((line_no + 1))
        line=${line%$'\r'}
        if [[ $line =~ ^[[:blank:]]*(#.*)?$ ]]; then continue; fi
        if [[ $line == '---' ]]; then
            if (( header == 0 )); then continue; fi
            [[ $header == 5 && ! ${required[@]+set} ]] ||
                fail "Secret 模板文档不完整或缺少必要字段：$input_file:$line_no"
            if [[ $secret != mongodb-auth ]]; then
                selected+=("$secret")
                included[$secret]=1
            fi
            header=0
            continue
        fi
        case $header in
            0) [[ $line == 'apiVersion: v1' ]] || fail "模板预期 apiVersion: v1：$input_file:$line_no" ;;
            1) [[ $line == 'kind: Secret' ]] || fail "模板预期 kind: Secret：$input_file:$line_no" ;;
            2)
                [[ $line =~ $metadata ]] || fail "模板 metadata 必须采用示例格式和 videoweb 命名空间：$input_file:$line_no"
                secret=${BASH_REMATCH[1]}
                [[ $secret == mongodb-auth || ${skippable[$secret]+set} ]] ||
                    fail "模板包含不支持的 Secret：$input_file:$line_no"
                [[ ! ${seen_secrets[$secret]+set} ]] || fail "模板包含重复的 Secret：$input_file:$line_no"
                seen_secrets[$secret]=1
                while IFS= read -r key; do required[$key]=1; done < <(template_keys "$secret")
                ;;
            3) [[ $line == 'type: Opaque' ]] || fail "模板预期 type: Opaque：$input_file:$line_no" ;;
            4) [[ $line == 'stringData:' ]] || fail "模板预期 stringData：$input_file:$line_no" ;;
            5)
                [[ $line =~ $entry ]] ||
                    fail "模板字段必须用 CHANGE_ME_* 占位：$input_file:$line_no"
                key=${BASH_REMATCH[1]}
                [[ ${required[$key]+set} ]] ||
                    fail "模板包含未知或重复字段：$input_file:$line_no"
                unset 'required[$key]'
                continue
                ;;
        esac
        header=$((header + 1))
    done
    [[ ${selected[0]+set} ]] || fail 'Secret 模板至少需要包含一份可生成的 Secret'
}

# 用仓库模板的固定缩进定位字段，同时确认字段仍在预期的映射里。
# 预览和写入共用校验，遇到模板变动时不会悄悄把密码写到其他字段。
render_app_config() {
    # mode 为 check 时仅核对模板，为 write 时写入嵌套在 Secret 中的 config.yaml。
    local secret=$1 mode=$2 file="${config_dir%/}/${templates[$1]}"
    # top 和 section 随模板缩进更新，用于拼出 data.mysql.password 这样的完整路径。
    local line top='' section='' indent name field placeholder source path value
    local omit_smtp=false
    local entry='^( *)([a-z][a-z0-9_]*):'
    local email_entry='^email:([[:blank:]]+#.*)?[[:blank:]]*$'
    # tokens、sources 和 seen 都以完整字段路径为键，分别记录占位符、取值来源和是否已匹配。
    local -A tokens=() sources=() seen=()
    if $skip_smtp && [[ $secret == vw-gateway-config ]]; then omit_smtp=true; fi
    [[ -f $file ]] ||
        fail "服务配置模板文件不存在：$file。可通过 --config-dir DIR 指定包含 ${templates[$secret]} 的目录。"
    [[ -r $file ]] || fail "无法读取服务配置模板：$file。请检查权限或通过 --config-dir DIR 指定其他目录。"
    while read -r field placeholder source; do
        tokens[$field]=$placeholder
        sources[$field]=$source
    done <<< "${bindings[$secret]}"

    while IFS= read -r line || [[ -n $line ]]; do
        line=${line%$'\r'}
        if [[ $line == *CHANGE_ME_* && $line =~ ^[[:blank:]]*# ]]; then
            continue
        fi
        if [[ $line =~ $entry ]]; then
            indent=${#BASH_REMATCH[1]}
            name=${BASH_REMATCH[2]}
            field=''
            # 模板的 0、2、4 空格分别对应顶层映射、二级字段和三级字段。
            # 每次进入新的顶层映射时清空 section，避免沿用上一段的父字段。
            case $indent in
                0) top=$name; section='' ;;
                2) section=$name; field=$top.$name ;;
                4) [[ ! $section ]] || field=$top.$section.$name ;;
            esac
            if [[ $secret == vw-gateway-config && $top == email && $indent == 0 && ! $line =~ $email_entry ]]; then
                fail "SMTP 模板请使用 email: 和缩进字段：$file"
            fi
            if [[ $field && ${tokens[$field]+set} ]]; then
                # 先确认完整路径和预期占位符一致，再按模式决定是否写入。
                path=$secret/config.yaml/$field
                [[ ! ${seen[$field]+set} ]] || fail "模板重复字段 $path"
                [[ $line == "${BASH_REMATCH[1]}$name: ${tokens[$field]}" ]] ||
                    fail "模板占位符与约定不符：$path"
                seen[$field]=1
                if [[ $mode == write ]]; then
                    # 跳过 SMTP 时只留空连接和认证字段，保留模板的字段结构与端口。
                    if $omit_smtp && [[ $top == email ]]; then
                        value=''
                    else
                        source=${sources[$field]}
                        value=${values[$source]}
                    fi
                    # 外层 YAML 的块内容再缩进四格，保留内层业务配置原有的层级。
                    printf '    %s%s: ' "${BASH_REMATCH[1]}" "$name"
                    yaml_string "$value"
                    printf '\n'
                fi
                continue
            fi
        fi
        [[ $line != *CHANGE_ME_* ]] || fail "模板包含未登记的占位符：$file"
        if [[ $mode == write ]]; then
            printf '    %s\n' "$line"
        fi
    done < "$file"

    while read -r field placeholder source; do
        [[ ${seen[$field]+set} ]] || fail "模板缺少字段 $secret/config.yaml/$field"
    done <<< "${bindings[$secret]}"
}

prepare_plan() {
    local secret key field placeholder source item
    local active=0
    config_dir=$(realpath -ms -- "$config_dir")
    for secret in "${selected[@]}"; do
        [[ ! ${skipped[$secret]+set} ]] || continue
        active=$((active + 1))
        if [[ ${templates[$secret]+set} ]]; then
            render_app_config "$secret" check
            # 业务配置逐项登记凭据依赖。跳过来源 Secret 后只能使用操作者给出的现有密码。
            while read -r field placeholder source; do
                if $skip_smtp && [[ $secret == vw-gateway-config && $field == email.* ]]; then continue; fi
                needed[$source]=1
                item=${source%%/*}
                if [[ ( ${skipped[$item]+set} || ! ${included[$item]+set} ) && ! ${supplied[$source]+set} ]]; then
                    # 在生成随机值或写文件前，指出受影响的业务字段和需要提供的凭据。
                    fail "$secret/config.yaml/$field 需要已有密码，请用 --set 提供 $source"
                fi
            done <<< "${bindings[$secret]}"
        fi
    done
    (( active > 0 )) || fail '至少保留一份 Secret'
    for key in "${auth_fields[@]}"; do
        secret=${key%%/*}
        if [[ ${included[$secret]+set} && ! ${skipped[$secret]+set} ]]; then needed[$key]=1; fi
    done
    local -a missing=()
    for field in "${smtp_fields[@]}"; do
        key=vw-gateway-config/$field
        if [[ ${needed[$key]+set} && ! ${supplied[$key]+set} ]]; then missing+=("$key"); fi
    done
    (( ${#missing[@]} == 0 )) || fail "请用 --set 提供 SMTP 参数：${missing[*]}，或使用 --skip-smtp"
    for key in "${!supplied[@]}"; do
        [[ ${needed[$key]+set} ]] || fail "$key 不会被本批次使用"
    done
    output_dir=$(realpath -ms -- "$output_dir")
    [[ ! -e $output_dir && ! -L $output_dir ]] || fail "输出目录已存在：$output_dir"
}

show_preview() {
    local secret key field placeholder source action
    printf '预览（videoweb）\n  Secret 模板：%s\n  服务模板目录：%s\n  输出目录：%s\n  Secret 文件：%s/secrets.yaml\n' \
        "$input_file" "$config_dir" "$output_dir" "$output_dir"
    for secret in "${selected[@]}"; do
        if [[ ${skipped[$secret]+set} ]]; then
            printf '  %s：跳过\n' "$secret"
        elif [[ $secret == elasticsearch-tls ]]; then
            # 列出 TLS Secret 实际包含的文件，单独注明 CA 私钥的本地路径。
            for field in "${tls_files[@]}"; do
                printf '  %s/stringData.%s：生成 → %s/es-tls/%s\n' "$secret" "$field" "$output_dir" "$field"
            done
            printf '  %s/es-tls/ca.key：仅保存在本地\n' "$output_dir"
        elif [[ ${templates[$secret]+set} ]]; then
            # 逐个预览 config.yaml 中的实际写入位置，只展示值从哪里取得。
            while read -r field placeholder source; do
                if $skip_smtp && [[ $secret == vw-gateway-config && $field == email.* ]]; then continue; fi
                action="复用 $source"
                if [[ ${source%%/*} == "$secret" ]]; then
                    # 应用自身的字段可以由操作者指定。未指定时，TLS 校验名取 SMTP 主机名，JWT 随机生成。
                    if [[ ${supplied[$source]+set} ]]; then action='使用指定值'
                    elif [[ $field == email.smtp_servername ]]; then action='复用 email.smtp_host'
                    else action='随机生成'
                    fi
                elif [[ ${skipped[${source%%/*}]+set} || ! ${included[${source%%/*}]+set} ]]; then
                    action="使用指定的已有凭据 $source"
                fi
                printf '  %s/config.yaml/%s：%s\n' "$secret" "$field" "$action"
            done <<< "${bindings[$secret]}"
            if $skip_smtp && [[ $secret == vw-gateway-config ]]; then
                printf '  %s/config.yaml/email：跳过 SMTP，保留模板端口，主机、账号、密码和 TLS 校验名留空\n' "$secret"
            fi
        else
            # 中间件凭据按 Secret 名筛选，只列出当前文档对应的字段。
            for key in "${auth_fields[@]}"; do
                [[ ${key%%/*} == "$secret" ]] || continue
                action='随机生成'
                if [[ ${supplied[$key]+set} ]]; then
                    action='使用指定值'
                elif [[ $key == nacos-auth/username || $key == nacos-auth/password ]]; then
                    action='使用内网默认值'
                fi
                printf '  %s/stringData.%s：%s\n' "$secret" "${key#*/}" "$action"
            done
        fi
    done
}

resolve_values() {
    local key
    for key in "${!supplied[@]}"; do values[$key]=${supplied[$key]}; done
    for key in "${auth_fields[@]}" vw-gateway-config/jwt.secret; do
        if [[ ${needed[$key]+set} && ! ${values[$key]+set} ]]; then
            case $key in
                nacos-auth/token)
                    values[$key]=$(openssl rand -base64 32) || fail "随机值生成失败：$key"
                    ;;
                nacos-auth/username|nacos-auth/password)
                    values[$key]=nacos
                    continue
                    ;;
                *)
                    values[$key]=$(openssl rand -hex 32)
                    ;;
            esac
            [[ -n ${values[$key]} ]] || fail "随机值生成失败：$key"
            generated+=("$key")
        fi
    done
    # 网关连接 smtp_host，并用 smtp_servername 校验 SMTP 服务端 TLS 证书。
    key=vw-gateway-config/email.smtp_servername
    if [[ ${needed[$key]+set} && ! ${values[$key]+set} ]]; then
        values[$key]=${values[vw-gateway-config/email.smtp_host]}
    fi
}

# 同一个 ES 节点证书同时用于 HTTPS 和 transport TLS。
generate_es_tls() {
    # index 用于给 OpenSSL 的 DNS SAN 编号，serial 是节点证书序列号。
    # cert_pub 和 key_pub 分别由证书和私钥提取，用于确认两者匹配。
    local dir=$1 name index=0 serial cert_pub key_pub
    mkdir -- "$dir"
    {
        printf '%s\n' '[req]' 'distinguished_name = dn' '[dn]' \
            '[ca]' 'basicConstraints = critical,CA:TRUE,pathlen:0' 'keyUsage = critical,keyCertSign,cRLSign' \
            'subjectKeyIdentifier = hash' \
            '[node]' 'basicConstraints = critical,CA:FALSE' 'keyUsage = critical,digitalSignature,keyEncipherment' \
            'extendedKeyUsage = serverAuth,clientAuth' 'subjectAltName = @names' '[names]'
        for name in "${es_names[@]}"; do
            index=$((index + 1))
            printf 'DNS.%s = %s\n' "$index" "$name"
        done
    } > "$dir/openssl.cnf"
    openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:3072 -out "$dir/ca.key" 2>/dev/null ||
        fail '无法生成 Elasticsearch CA 私钥'
    openssl req -new -x509 -sha256 -days 3650 -config "$dir/openssl.cnf" -extensions ca \
        -subj '/CN=VideoWeb Elasticsearch CA' -key "$dir/ca.key" -out "$dir/ca.crt"
    openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:3072 -out "$dir/tls.key" 2>/dev/null ||
        fail '无法生成 Elasticsearch TLS 私钥'
    openssl req -new -sha256 -config "$dir/openssl.cnf" -subj '/CN=elasticsearch' \
        -key "$dir/tls.key" -out "$dir/tls.csr"
    serial=$(openssl rand -hex 16)
    openssl x509 -req -sha256 -days 365 -in "$dir/tls.csr" \
        -CA "$dir/ca.crt" -CAkey "$dir/ca.key" -set_serial "0x01$serial" \
        -extfile "$dir/openssl.cnf" -extensions node -out "$dir/tls.crt" 2>/dev/null ||
        fail '无法签发 Elasticsearch TLS 证书'
    openssl verify -CAfile "$dir/ca.crt" -purpose sslclient "$dir/tls.crt" >/dev/null
    for name in "${es_names[@]}"; do
        openssl verify -CAfile "$dir/ca.crt" -purpose sslserver -verify_hostname "$name" "$dir/tls.crt" >/dev/null
    done
    cert_pub=$(openssl x509 -in "$dir/tls.crt" -pubkey -noout)
    key_pub=$(openssl pkey -in "$dir/tls.key" -pubout)
    [[ $cert_pub == "$key_pub" ]] || fail 'Elasticsearch TLS 证书与私钥不匹配'
    rm -- "$dir/openssl.cnf" "$dir/tls.csr"
}

write_secrets() {
    local secret key file line
    for secret in "${selected[@]}"; do
        [[ ! ${skipped[$secret]+set} ]] || continue
        printf '%s\n' '---' 'apiVersion: v1' 'kind: Secret' \
            "metadata: {name: $secret, namespace: videoweb}" 'type: Opaque' 'stringData:'
        if [[ $secret == elasticsearch-tls ]]; then
            # 保留 PEM 的原有行结构，Kubernetes 会把每个键投射为单独的证书文件。
            for file in "${tls_files[@]}"; do
                printf '  %s: |\n' "$file"
                while IFS= read -r line; do printf '    %s\n' "$line"; done < "$stage_dir/es-tls/$file"
            done
        elif [[ ${templates[$secret]+set} ]]; then
            printf '  config.yaml: |\n'
            render_app_config "$secret" write
        else
            # 普通凭据逐字段输出，共享密码取自已解析的 values。
            for key in "${auth_fields[@]}"; do
                [[ ${key%%/*} == "$secret" ]] || continue
                printf '  %s: ' "${key#*/}"
                yaml_string "${values[$key]}"
                printf '\n'
            done
        fi
    done
}

cleanup() {
    if [[ $stage_dir ]]; then rm -rf -- "$stage_dir"; fi
    if [[ $lock_dir ]]; then rmdir -- "$lock_dir"; fi
}

publish() {
    # 把目录锁和临时目录放在成品旁边，确保最后能在同一文件系统发布整批材料。
    local parent=${output_dir%/*} lock="$output_dir.lock"
    mkdir -p -- "${parent:-/}"
    trap cleanup EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM
    mkdir -- "$lock" 2>/dev/null || fail "无法锁定输出目录：$lock"
    lock_dir=$lock
    [[ ! -e $output_dir && ! -L $output_dir ]] || fail "输出目录已存在：$output_dir"
    stage_dir=$(mktemp -d -- "$output_dir.tmp.XXXXXXXX")
    if [[ ${included[elasticsearch-tls]+set} && ! ${skipped[elasticsearch-tls]+set} ]]; then
        generate_es_tls "$stage_dir/es-tls"
    fi
    write_secrets > "$stage_dir/secrets.yaml"
    # 临时目录与目标同级，整批发布。-nT 避免覆盖或移入并发创建的目标。
    mv -nT -- "$stage_dir" "$output_dir"
    [[ ! -d $stage_dir ]] || fail "输出目录已存在：$output_dir"
    stage_dir=''
}

show_result() {
    local key file
    printf 'Secret 文件：%s/secrets.yaml\n' "$output_dir"
    if [[ ${included[elasticsearch-tls]+set} && ! ${skipped[elasticsearch-tls]+set} ]]; then
        for file in "${tls_files[@]}" ca.key; do printf '证书材料：%s/es-tls/%s\n' "$output_dir" "$file"; done
    fi
    if [[ ${generated[0]+set} && -t 1 ]]; then
        printf '随机密码和密钥仅在本次运行中显示一次，请妥善保存。\n'
        for key in "${generated[@]}"; do printf '  %s: %s\n' "$key" "${values[$key]}"; done
    fi
    printf 'Secret YAML 包含明文凭据，请限制访问。\n'
}

parse_args "$@"
load_input_template
prepare_plan
if $dry_run; then
    show_preview
    exit 0
fi
command -v openssl >/dev/null || fail '需要安装 OpenSSL'
resolve_values
publish
show_result
