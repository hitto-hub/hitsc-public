# problem scripts templates

このディレクトリには、問題作成時に使うbuild/check scriptのテンプレートを置いています。

新規問題を作るときは、`examples/problems/<problem-id>` に問題ディレクトリを作り、このディレクトリのテンプレートを参考に `scripts/build.sh` やAnsible playbookを配置します。

実際にworkerで `problem build` / `ticket start` する場合は、問題ディレクトリを `/var/lib/hitsc-firecracker/problems/<problem-id>` へ配置してから使います。新規問題の最初の雛形は `hitsc problem init <problem-id> --output examples/problems` でも作れます。

## buildとは何か

`hitsc problem build <problem-id>` は、Firecracker VMを起動するコマンドではありません。

問題作者が、参加者に配る初期状態のdisk imageを作るためのコマンドです。

HITSCではrootfsが次の順で流れます。

```text
base rootfs
  -> hitsc problem build
problem rootfs template
  -> hitsc ticket start / reset --hard
ticketごとのinstance rootfs
```

つまり `problem build` が作るものは、ticketごとのVM diskそのものではなく、そのコピー元になる問題用templateです。

例:

```text
/var/lib/hitsc-firecracker/rootfs/ubuntu-24.04-base.ext4
  -> /var/lib/hitsc-firecracker/problems/nginx-001/rootfs.base.ext4
      -> /var/lib/hitsc-firecracker/instances/tkt-.../rootfs.ext4
```

複数VM問題では、nodeごとにtemplate rootfsを作ります。

```text
base rootfs
  -> server.rootfs.base.ext4
  -> client1.rootfs.base.ext4
  -> client2.rootfs.base.ext4
```

## hitsc problem buildの呼び出し方

`hitsc problem build <problem-id>` は、デフォルトでは `shell` backendとして問題ディレクトリ内の `scripts/build.sh` が存在すれば実行します。

実行時には、問題ディレクトリが第1引数として渡されます。

```bash
/var/lib/hitsc-firecracker/problems/<problem-id>/scripts/build.sh \
  /var/lib/hitsc-firecracker/problems/<problem-id>
```

そのため `build.sh` 側では、次のように `PROBLEM_DIR` を決めるのが基本です。

```bash
PROBLEM_DIR="${1:-$(cd "$(dirname "$0")/.." && pwd)}"
```

`build.sh` が存在しない場合、HITSCはscript実行を省略し、`problem.yaml` に書かれた `rootfs_template` が存在するかだけを確認します。

`problem.yaml` に `build.backend: ansible-rootfs` を指定した場合は、`scripts/build.sh` ではなく `build.playbook` のAnsible playbookを実行します。
例は [ansible-rootfs.yml](ansible-rootfs.yml) と [../problems/ansible-rootfs-001](../problems/ansible-rootfs-001/README.md) を参照してください。

## build.shが典型的に行うこと

単一VM問題の典型的な `build.sh` は、次の処理を行います。

```text
1. base rootfsが存在するか確認する
2. problem rootfs templateが既に存在するか確認する
3. base rootfsを rootfs.base.ext4 へコピーする
4. rootfs.base.ext4 をloop mountする
5. hostnameや問題用ファイルを書く
6. ssh / systemd-networkd / nginx / dockerなど必要なserviceをenableする
7. inject-bug.shなどで壊れた初期状態を作る
8. unmountする
```

複数VM問題では、これをnodeごとに行います。

```text
server.rootfs.base.ext4
client.rootfs.base.ext4
router.rootfs.base.ext4
```

## build.shが行わないこと

`build.sh` は次のことを行いません。

```text
- Firecrackerを起動しない
- ticketを発行しない
- instance rootfsを作らない
- TAP / bridge / network namespaceを作らない
- 採点を実行しない
```

これらは `ticket start` や `ticket score` の責務です。

## テンプレート

### build-single-rootfs.sh

[build-single-rootfs.sh](build-single-rootfs.sh) は、単一rootfs問題向けです。

想定する出力:

```text
/var/lib/hitsc-firecracker/problems/<problem-id>/rootfs.base.ext4
```

向いている問題:

```text
- nginx-001のような単一VM問題
- smoke test
- 1台のLinuxサーバ内で完結する問題
```

コピーして使う例:

```bash
install -D -m 0755 examples/problem-scripts/build-single-rootfs.sh \
  /var/lib/hitsc-firecracker/problems/nginx-002/scripts/build.sh
```

最低限編集する場所:

```bash
PROBLEM_ID="${PROBLEM_ID:-example-001}"
BASE_ROOTFS="${BASE_ROOTFS:-/var/lib/hitsc-firecracker/rootfs/ubuntu-24.04-base.ext4}"
```

問題ごとの壊し込みは、テンプレート内に直接書いてもよいですが、`scripts/inject-bug.sh` に分けると読みやすくなります。

```bash
if [[ -x "${PROBLEM_DIR}/scripts/inject-bug.sh" ]]; then
  "${PROBLEM_DIR}/scripts/inject-bug.sh" "${MOUNT_DIR_EFFECTIVE}"
fi
```

### build-multi-rootfs.sh

[build-multi-rootfs.sh](build-multi-rootfs.sh) は、複数node / 複数rootfs問題向けです。

想定する出力:

```text
/var/lib/hitsc-firecracker/problems/<problem-id>/server.rootfs.base.ext4
/var/lib/hitsc-firecracker/problems/<problem-id>/client.rootfs.base.ext4
```

向いている問題:

```text
- server / client の2台問題
- router / server / client のような中規模問題
- nodeごとにhostnameや初期設定を変えたい問題
```

最低限編集する場所:

```bash
declare -a NODES=(
  "server"
  "client"
)

declare -A ROOTFS_TEMPLATE_BY_NODE=(
  ["server"]="${PROBLEM_DIR}/server.rootfs.base.ext4"
  ["client"]="${PROBLEM_DIR}/client.rootfs.base.ext4"
)

declare -A BASE_ROOTFS_BY_NODE=(
  ["server"]="/var/lib/hitsc-firecracker/rootfs/ubuntu-24.04-base.ext4"
  ["client"]="/var/lib/hitsc-firecracker/rootfs/ubuntu-24.04-base.ext4"
)
```

`problem.yaml` の `topology.nodes[].image.rootfs_template` と、`build.sh` が作るpathは必ず一致させます。

```yaml
topology:
  nodes:
    - name: server
      image:
        rootfs_template: /var/lib/hitsc-firecracker/problems/example/server.rootfs.base.ext4
    - name: client
      image:
        rootfs_template: /var/lib/hitsc-firecracker/problems/example/client.rootfs.base.ext4
```

## なぜsudoが必要なのか

多くの `build.sh` は ext4 raw imageをloop mountして中身を書き換えます。

```bash
mount -o loop rootfs.base.ext4 /tmp/mount
```

この操作にはroot権限が必要です。そのため、通常は次のように実行します。

```bash
sudo hitsc problem build <problem-id>
```

ただし、単にbase rootfsをコピーするだけのbuildならroot不要で動く場合もあります。

## 冪等性

テンプレートでは、既にrootfs templateが存在する場合は何もしないようにしています。

```text
rootfs template already exists: ...
```

再生成したい場合は `FORCE_REBUILD=1` を指定します。

```bash
sudo FORCE_REBUILD=1 hitsc problem build <problem-id>
```

これにより、古い `rootfs.base.ext4` を削除してbase rootfsから作り直します。

## 安全上の注意

`build.sh` はroot権限で動くことが多いため、次の点に注意してください。

```text
- 書き込み先rootfs templateはproblem directory配下に限定する
- mountしたrootfsはtrapで必ずunmountする
- rm -rfを安易に使わない
- base rootfsを直接編集しない
- ticket instance配下のrootfsをbuild.shから触らない
- 問題の初期状態はproblem rootfs templateに閉じ込める
```

テンプレートでは、rootfs templateの書き込み先が `PROBLEM_DIR` 配下か確認しています。

```bash
require_under_problem_dir "${ROOTFS_TEMPLATE}"
```

## network設定について

MVPでは、guest側のnetwork設定は `ticket start` / `reset --hard` 時にも `problem.yaml` からrootfsへ注入されます。

そのため、通常の問題では `build.sh` で `/etc/systemd/network/*.network` を固定生成しなくても構いません。

ただし、次のような場合はbuild時に書いてもよいです。

```text
- rootfs単体で手動起動テストしたい
- 問題上、初期network設定そのものを壊したい
- 複数NICの名前や設定を問題作者が明示的に管理したい
```

HITSCでは独自の `hitsc-network.service` を入れず、guest内の通常の `systemd-networkd` 設定に寄せる方針です。

## buildとticket startの違い

`problem build`:

```text
問題作者が実行する
問題用rootfs templateを作る
Firecrackerは起動しない
```

`ticket start`:

```text
参加者の挑戦単位で実行する
problem rootfs templateをticket用にコピーする
Firecracker microVMを起動する
network namespace / TAP / bridgeを作る
```

`reset --hard`:

```text
既存のticket instanceを止める
ticket用rootfsを削除する
problem rootfs templateから再コピーする
再起動する
```

この分離により、問題作者は「初期状態のdiskを作る工程」と「参加者ごとのVMを起動する工程」を分けて管理できます。
