# MDQ Gotenberg 扩展

此分支基于上游 `v9.10.3`，增加 `X-MDQ-Timeout-Ms` 请求头。正整数表示当前 multipart 请求的毫秒预算，`0` 表示不设置业务期限；没有此请求头时保留上游 `API_TIMEOUT` 行为。非法值返回 HTTP 400。

`GET /mdq/capabilities` 返回 `{"request_timeout":1}`。带超时请求头的响应包含 `X-MDQ-Timeout-Protocol: 1`；服务端确认期限到期时还返回 `X-MDQ-Timeout-Exceeded: 1`。客户端仍须按自己的截止时间取消请求，因为网络传输时间不属于服务端可观察范围。

从子模块根目录构建正式镜像。

```sh
docker build -f build/Dockerfile.mdq -t 172.16.10.67:15000/mdq-parser/gotenberg:9.10.3 .
```

构建继承 Gotenberg 9.10.3 运行环境，编译本仓 Gotenberg 二进制，并从已验收的旧镜像复制 `sawyer-fonts` 对应目录；文泉驿正黑和微米黑由包管理器安装。旧镜像可能含有仅限内部使用的字体，发布镜像前须核对字体来源和分发许可。构建时可用 `GO_IMAGE`、`GOTENBERG_IMAGE`、`FONT_IMAGE` 参数替换等效的可读镜像引用。
