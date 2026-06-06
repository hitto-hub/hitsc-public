# HITSC Examples

このディレクトリには、問題作成と検証に使うサンプルを置きます。

問題作成の全体フローは [../docs/problem-authoring/problem-authoring-workflow.md](../docs/problem-authoring/problem-authoring-workflow.md) にあります。
`hitsc problem init` のscaffold仕様は [../docs/problem-authoring/problem-init-design.md](../docs/problem-authoring/problem-init-design.md) にあります。
`hitsc problem init` の実践手順は [../docs/problem-authoring/problem-init-guide.md](../docs/problem-authoring/problem-init-guide.md) にあります。
サンプル問題の読み方は [../docs/problem-authoring/examples-guide.md](../docs/problem-authoring/examples-guide.md) にあります。

```text
examples/problem-yaml/:
  problem.yamlの最小・単一node topology・複数VM topology雛形

examples/problem-scripts/:
  scripts/build.sh、inject-bug.sh、check.sh の考え方と雛形

examples/problems/:
  実際に動かすサンプル問題
```

新しい問題の雛形は次のように作れます。

```bash
hitsc problem init my-problem-001 --template single-node-topology --output examples/problems
```

## problem.yaml examples

- [single-vm.problem.yaml](problem-yaml/single-vm.problem.yaml)
  - 単一VM問題の短い書き方
  - top-level `image` / `runtime` / `network` を使う
- [single-node-topology.problem.yaml](problem-yaml/single-node-topology.problem.yaml)
  - 単一nodeでも `topology` 形式で書く例
  - 将来multi-VM化しやすい
- [multi-vm.problem.yaml](problem-yaml/multi-vm.problem.yaml)
  - 複数VM、複数network、nodeごとのNICを定義する例
- [ansible-rootfs.problem.yaml](problem-yaml/ansible-rootfs.problem.yaml)
  - `build.backend: ansible-rootfs` でrootfs templateを作る例

## script examples

- [problem-scripts/README.md](problem-scripts/README.md)
  - `build.sh` が何をするか
  - rootfs templateをどう作るか
  - `check.sh` を外部観測中心にする理由
- [problem-scripts/ansible-rootfs.yml](problem-scripts/ansible-rootfs.yml)
  - worker上の `ansible-playbook` でmount済みrootfsを編集する最小playbook

## sample problems

- [smoke-001](problems/smoke-001/README.md)
  - Firecracker起動、TAP、SSH到達性を確認する最小問題
- [nginx-001](problems/nginx-001/README.md)
  - nginxが起動しない単一VMトラブルシューティング問題
- [nginx-response-001](problems/nginx-response-001/README.md)
  - nginxは起動しているが期待したHTTP応答にならない、設定優先順位調査の単一node問題
- [nginx-permission-001](problems/nginx-permission-001/README.md)
  - nginxは起動しているがdocument rootの権限により期待したHTTP応答にならない単一node問題
- [systemd-override-001](problems/systemd-override-001/README.md)
  - 単一node topologyでsystemd drop-in overrideによるservice障害を扱うテンプレート寄り問題
- [ansible-rootfs-001](problems/ansible-rootfs-001/README.md)
  - `build.backend: ansible-rootfs` でrootfs templateを作るsmoke問題
- [ansible-rootfs-multi-001](problems/ansible-rootfs-multi-001/README.md)
  - `build.nodes` でnode別Ansible playbookを使うmulti-VM smoke問題
- [web-client-001](problems/web-client-001/README.md)
  - server/client構成のmulti-VM topologyサンプル
- [docker-iptables-001](problems/docker-iptables-001/README.md)
  - Docker、iptables、multi-VM、namespace、採点を含む実用寄りの問題

## workerへ配置する

サンプル問題をworker data dirへ配置する例:

```bash
sudo mkdir -p /var/lib/hitsc-firecracker/problems
sudo cp -a examples/problems/smoke-001 /var/lib/hitsc-firecracker/problems/
sudo cp -a examples/problems/nginx-001 /var/lib/hitsc-firecracker/problems/
sudo cp -a examples/problems/nginx-response-001 /var/lib/hitsc-firecracker/problems/
sudo cp -a examples/problems/nginx-permission-001 /var/lib/hitsc-firecracker/problems/
sudo cp -a examples/problems/systemd-override-001 /var/lib/hitsc-firecracker/problems/
sudo cp -a examples/problems/ansible-rootfs-001 /var/lib/hitsc-firecracker/problems/
sudo cp -a examples/problems/ansible-rootfs-multi-001 /var/lib/hitsc-firecracker/problems/
sudo cp -a examples/problems/web-client-001 /var/lib/hitsc-firecracker/problems/
sudo cp -a examples/problems/docker-iptables-001 /var/lib/hitsc-firecracker/problems/
```

`rootfs.base.ext4` や node別 `*.rootfs.base.ext4` が存在しない場合は、各問題の `scripts/build.sh` または問題作成手順に従って生成します。
