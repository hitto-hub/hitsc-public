# smoke-001

Firecracker workerの基盤動作確認用問題です。

確認対象:

- microVMが起動する
- 1 instance = 1 TAPで疎通できる
- guestのSSH port 22へ到達できる
- `ssh root@<guest_ip>` に `hitsc` passwordで入れる

これはnginxなどのアプリケーション障害問題ではありません。
