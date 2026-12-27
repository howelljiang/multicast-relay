# OpenWrt IPTV Multicast Relay (`multicast-relay`)

一站式 OpenWrt IPTV 软路由插件：集 **组播转单播中继**、**官方机顶盒 IGMP 共存代理**、**机顶盒通信被动抓包自动提取密钥**、**原生 Intel VAAPI/QSV 硬件解码转码（无需 Docker）**、**4K HEVC 智能原画直通**、**EPG 节目单与 7 天回放代理**、**Jellyfin / VLC 完整接入** 与 **中文 LuCI 管理界面** 于一体。

---

## 核心特性

1. **官方机顶盒无感共存（内置原生 IGMP 代理）**
   - 纯 Go 实现 Linux 内核组播路由代理（`MRT_INIT` / `MRT_ADD_VIF` / `MRT_ADD_MFC`），支持 IGMPv1/v2/v3，无需外部 `igmpproxy`，不影响原厂 IPTV 机顶盒正常直播与点播。
2. **机顶盒被动抓包与密钥自动热更新**
   - 旁路监听机顶盒接口的 HTTP 通信（支持 TCP 乱序重组、gzip 解压、离线导入 `.pcap/.pcapng`），当运营商轮换 `userToken` / `license` / `sign` / `stbId` / 接口域名时自动提取并同步到 `models.json`，免重启热重载。
3. **原生硬件解码 / 转码（无需 Docker）+ 4K 原画智能直通**
   - 支持在 x86_64 Intel 核显软路由（如 N5105 / N6005 / N100 等）上原生调用 `/dev/dri/renderD128` 进行 VAAPI 硬件解码、去隔行与 H.264 硬编码。
   - `/playlist-transcode.m3u` 支持 **智能分流**：**4K / 超高清 / HEVC 频道自动保留原画直通**，普通高清/隔行扫描频道走路由器核显硬转。
   - 共享 GOP 关键帧缓存 + 换台即时释放空闲组播组（避免触发运营商 OLT 并发组播数限制）。
4. **Jellyfin 完整接入（直播 + 节目指南 + 7 天回放）**
   - 自动输出带实时分组、`catchup` 回看标签与代理台标的 M3U 列表；
   - 自动生成准确北京时间（`+0800`，自动解析 OpenWrt `/etc/TZ`）的 XMLTV `/epg.xml`；
   - 自动生成过去 7 天已播节目的 `.strm` 文件目录，Jellyfin 添加点播媒体库即可直接回看；
   - 提供可选的 Jellyfin 低延迟 HLS + 自动绕过本地代理脚本（`scripts/install-jellyfin-fast-iptv.sh`）。
5. **VLC / MPV / 第三方播放器 & 内置中文 Web / LuCI 界面**
   - 全中文 LuCI2 界面：**状态 / 频道 / 节目（7天回看）/ 转码 / 设置 / 嗅探**；
   - 内置轻量 Web 播放器（`http://<路由器IP>:8088/`），支持一键直播与回放。

---

## 快速安装

前往 [Releases](https://github.com/howelljiang/multicast-relay/releases) 下载对应架构的安装包：

### 方式 A：OpenWrt 21.02 ~ 24.10（`opkg`）

```sh
opkg update
opkg install tcpdump
opkg install multicast-relay_*_x86_64.ipk luci-app-multicast-relay_*_all.ipk
# ARM64 路由器请安装 multicast-relay_*_aarch64_generic.ipk
```

### 方式 B：OpenWrt 25.12+（`apk`）或通用一键安装压缩包

```sh
# 确保系统已安装 tcpdump（apk add tcpdump 或 opkg install tcpdump）
tar -xzf multicast-relay-openwrt-*-x86_64.tar.gz
cd multicast-relay-openwrt-*-x86_64
sh ./install.sh
```

安装完成后刷新 OpenWrt 管理页面，进入 **「服务 → IPTV 组播中继」**。

### （可选）在 x86_64 Intel 核显软路由上启用原生硬件转码（零 Docker）

如果希望路由器本机启用 Intel VAAPI 硬件解码/转码（不安装也可正常直通、代理、抓包和回放），在一台装有 Docker 的电脑上执行：

```bash
./scripts/install-ffmpeg-hw-x86_64.sh root@192.168.1.1
```

该脚本会在你的电脑上临时提取 `jellyfin-ffmpeg7` + Intel `iHD_drv_video.so` + glibc 独立运行库并推送到路由器 `/usr/lib/multicast-relay/ffmpeg-hw`，**路由器本身无需安装 Docker**。

---

## 初次配置指南

1. **配置网口（LuCI → 服务 → IPTV 组播中继 → 设置 → 基本设置）**
   - **IPTV 组播上游接口**：选择运营商 IPTV WAN 接口（如 `pppoe-itv_wan`）。
   - **启用官方机顶盒共存（内置 IGMP 代理）**：勾选，并在 **官方机顶盒接口 / 网桥** 中选择机顶盒专用网桥（如 `br_itv`）。
2. **自动获取机顶盒凭据（如使用默认湖南电信 Provider）**
   - 切到 **「抓包与密钥」** 标签页，开启被动抓包与自动提取，监听接口选机顶盒网桥（如 `br_itv`）；
   - 打开官方机顶盒开机/切几个台（或在 **「嗅探」** 页面导入离线 `.pcap/.pcapng`），系统会自动提取 `userId` / `userToken` / `stbId` / `license` 并写入 `/etc/multicast-relay/providers/default/models.json`；
   - 回到 **「状态」** 页面点击 **「立即刷新频道与节目单」**。
   - *其他省份/运营商*：可在 `/etc/multicast-relay/providers/<名称>/` 下新增自定义 `provider.js` + `models.json`，详见 [docs/IPTV_PROVIDER_RUNTIME_DESIGN.md](docs/IPTV_PROVIDER_RUNTIME_DESIGN.md)。

---

## Jellyfin 与 VLC 接入地址

假设路由器 IP 为 `192.168.1.1`，默认端口 `8088`：

| 用途 | 地址 | 说明 |
| --- | --- | --- |
| **Jellyfin 直播（推荐）** | `http://192.168.1.1:8088/playlist-transcode.m3u` | **4K 频道自动原画直通** + 普通高清/隔行频道路由器硬转，兼容全端 |
| **VLC / MPV / 原画直出** | `http://192.168.1.1:8088/playlist.m3u` | 全频道原始 MPEG-TS 直通，延迟最低 |
| **XMLTV 节目指南（EPG）** | `http://192.168.1.1:8088/epg.xml` | 准确 `+0800` 北京时间、自动代理台标 |
| **VLC 7 天回放列表** | `http://192.168.1.1:8088/playlist-replay.m3u` | 直接加载过去 7 天全部可回看节目 |
| **内置网页播放器** | `http://192.168.1.1:8088/` | 无需客户端，浏览器直接看直播与回放 |

### Jellyfin 配置建议
1. **添加 M3U 调谐器**：填入 `http://192.168.1.1:8088/playlist-transcode.m3u`，**取消勾选「以原生帧率读取输入」**（避免 `-re` 拖慢起播）。
2. **添加 XMLTV 指南数据**：填入 `http://192.168.1.1:8088/epg.xml`，点击「刷新指南数据」。
3. **（可选）Jellyfin 7 天回放媒体库**：在插件设置中开启 STRM 生成，将路由器 `/etc/multicast-relay/strm` 通过 SMB/NFS 挂载到 Jellyfin 宿主机并添加为媒体库。
4. **（可选）Jellyfin Web 直播低延迟加速**：在 Linux Jellyfin 宿主机上运行：
   ```bash
   sudo ./scripts/install-jellyfin-fast-iptv.sh
   ```
   仅对本地路由器直播流将 HLS 切片压至 1 秒、自动绕过 `HTTP_PROXY` 防止僵尸连接、并修复广播 AAC 音轨导致的浏览器闪烁，对电影/剧集零影响。

---

## 从源码编译与打包

```bash
# 运行全部单元测试与静态检查
make test lint

# 编译本机或 OpenWrt 静态二进制
make build
make build-openwrt

# 一键产出 x86_64 / aarch64 标准 .ipk 与通用 .tar.gz 安装包（输出在 ./dist/）
make package
```

## License

[MIT](LICENSE)
