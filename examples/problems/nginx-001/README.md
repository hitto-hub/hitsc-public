# nginx-001

nginxが起動せず、HTTP 200が返らない状態を修復する問題です。

参加者の想定調査:

```bash
systemctl status nginx
journalctl -xeu nginx
nginx -t
vi /etc/nginx/sites-enabled/default
systemctl restart nginx
curl http://127.0.0.1/
```

`rootfs.base.ext4` は、この問題用にバグを注入済みのext4 raw imageとして配置してください。
