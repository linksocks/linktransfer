[![GitHub Stars](https://img.shields.io/github/stars/linksocks/linktransfer?style=flat&logo=github)](https://github.com/linksocks/linktransfer) [![GitHub Actions Workflow Status](https://img.shields.io/github/actions/workflow/status/linksocks/linktransfer/ci.yml?logo=github&label=Tests)](https://github.com/linksocks/linktransfer/actions) ![Go Version](https://img.shields.io/github/go-mod/go-version/linksocks/linktransfer) [![Go Reference](https://pkg.go.dev/badge/github.com/linksocks/linktransfer.svg)](https://pkg.go.dev/github.com/linksocks/linktransfer) [![Docker Pulls](https://img.shields.io/docker/pulls/jackzzs/linktransfer)](https://hub.docker.com/r/jackzzs/linktransfer) ![License](https://img.shields.io/github/license/linksocks/linktransfer)

# Linktransfer

Linktransfer 是一个通过短码在两台机器之间传输文件、文件夹或文本的命令行工具。

[English / 英文文档](README.md)

## 功能

1. 两端各一条命令即可完成收发，无需预配服务器。
2. 近乎无限流量，高速传输（中继模式和打洞成功时均能跑满带宽）。
3. 断点续传，传输中断后自动恢复。
4. 内网自动打洞，局域网传输无需额外配置。
5. 可通过 [linksocks.js](https://github.com/linksocks/linksocks.js) 自部署中转服务器，支持部署到 Cloudflare。
6. 使用 Go 编写，轻量高效，跨平台支持。

## 快速开始

### 发送文件

```bash
# 发送端：选择要发送的文件
lt send ./path/to/file

# 终端会输出接收命令，例如：
#   lt recv 2f4e8c1d4a9b7c10

# 接收端：运行上面输出的命令
lt recv 2f4e8c1d4a9b7c10
```

发送端会分别输出 POSIX Shell、PowerShell 和 Windows 命令提示符（CMD）对应的接收命令，请在接收端选择匹配的那一条。CMD 命令使用 Windows 自带 PowerShell 的编码参数方式，避免特殊字符被命令行错误解析。

### 传输确认

在需要确认的一端添加 `--ask`，两端独立控制是否确认。确认时会按目录层级展示文件清单、文件和目录数量及传输大小，自动省略过长的名称、过深的路径和过多的条目，并显示剩余数量。使用 `--zip` 打包目录时，清单展示原始文件及 ZIP 打包提示。

```bash
lt send ./project --zip --ask
lt recv <code> --ask
```

### 文件权限

接收的文件默认使用接收端系统的权限设置，并保留源文件的最后修改时间。如需同时保留源文件权限，可在接收端添加 `--preserve-permissions`：

```bash
lt recv 2f4e8c1d4a9b7c10 --preserve-permissions
```

文件权限在成功接收后恢复，ZIP 解压后的文件也遵循该规则。不传输文件所有者及 ACL，具体权限支持取决于接收端平台。

### ZIP 解压限制

接收端会在传输前检查 ZIP 压缩文件本身的大小，并在解压前检查声明的展开体积、实际写入时继续限制展开数据。默认压缩归档最多 50 GiB、单个展开文件最多 10 GiB、全部展开内容最多 50 GiB。如需接收更大的 ZIP，可在接收端调整：

```bash
lt recv <code> --max-archive-bytes 100GiB --max-archive-file-size 100GiB --max-archive-size 300GiB
```

大小单位支持字节（`B`）、十进制单位（`KB`、`MB`、`GB`、`TB`）和二进制单位（`KiB`、`MiB`、`GiB`、`TiB`）。限制仅作用于 ZIP 归档，普通文件传输不受影响。

### 发送文本

```bash
# 发送端
lt send --text "hello from linktransfer"

# 接收端
lt recv <code>
```

### 使用自部署服务器

```bash
# 发送端
lt send ./file --url ws://your-server:8765

# 接收端
lt recv <code> --url ws://your-server:8765
```

## 安装

### Golang 版本

```bash
go install github.com/linksocks/linktransfer/cmd/lt@latest
```

或从 [Releases 页面](https://github.com/linksocks/linktransfer/releases) 下载预编译二进制文件。

### Docker

以下命令适用于 Linux 或 macOS 上兼容 Bash 的 Shell。将宿主机当前目录挂载到容器的 `/data`，并使用当前用户的 UID 和 GID 运行容器，以便正常读写文件。

```bash
# 发送当前目录中的文件
docker run --rm -i --user "$(id -u):$(id -g)" -v "$PWD:/data" -w /data jackzzs/linktransfer send ./file

# 将文件接收到当前目录（请替换示例传输码）
docker run --rm -i --user "$(id -u):$(id -g)" -v "$PWD:/data" -w /data jackzzs/linktransfer recv 2f4e8c1d4a9b7c10
```

容器退出并删除后，接收的文件仍保留在宿主机挂载目录中。

## 自部署服务器

默认情况下，linktransfer 连接公共 linksocks 服务（`ws://l.zetx.tech`）。如需完全掌控传输通道，可自行部署中转服务器。

[linksocks.js](https://github.com/linksocks/linksocks.js) 是轻量中继服务，可部署到 Cloudflare Worker。

[![Deploy to Cloudflare](https://deploy.workers.cloudflare.com/button)](https://deploy.workers.cloudflare.com/?url=https://github.com/linksocks/linksocks.js)

部署完成后，两端通过 `--url` 指定服务器即可：

```bash
lt send ./file --url ws://your-server:8765
lt recv <code> --url ws://your-server:8765
```

更多选项请参阅 [linksocks 文档](https://github.com/linksocks/linksocks)。


## 许可证

Linktransfer 基于 MIT 许可证开源。

感谢 [Linux.do](https://linux.do) 支持进行开源推广。
