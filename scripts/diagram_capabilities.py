#!/usr/bin/env python3
"""生成 Prism 框架能力全景图（两页：分层架构 / 契约到生成物）。"""

from PIL import Image, ImageDraw, ImageFont

FONT = "/System/Library/Fonts/STHeiti Medium.ttc"
W, H = 1500, 1080
BG = (250, 250, 252)
INK = (32, 36, 44)
MUTED = (110, 118, 130)
LINE = (196, 202, 212)

# 分层配色（由下到上渐深）
LAYER = [
    ("L1", "传输", "pkg/net", "TCP / UDP / 内存传输", "不认识命令号", (232, 240, 254), (30, 64, 175)),
    ("L2", "分帧", "pkg/frame", "帧体 → cmd / seq / 载荷", "不 import protobuf", (226, 236, 252), (30, 64, 175)),
    ("L3", "会话", "pkg/session", "连接 / 绑定 / 配对 / 有序关闭", "不反序列化业务消息", (219, 231, 250), (30, 58, 158)),
    ("L4", "交互", "pkg/interaction", "Context / Pipeline / Egress / Scheduler / Hook", "不依赖装配", (243, 232, 255), (91, 33, 182)),
    ("L5", "生成", "internal/gen", "IR → Driver → Emitter → Sink", "纯内存，单落盘点", (253, 230, 243), (161, 21, 105)),
    ("L6", "装配", "pkg/assembly", "配置 + 生成物 → Runtime", "Build 不联网", (255, 237, 213), (154, 52, 18)),
    ("L7", "业务", "services/<svc>/", "handler / api / reqctx / store", "只依赖生成物与运行时", (220, 252, 231), (22, 101, 52)),
]


def font(size):
    return ImageFont.truetype(FONT, size)


def text(d, xy, s, size=18, fill=INK, anchor="la"):
    d.text(xy, s, font=font(size), fill=fill, anchor=anchor)


def rounded(d, box, r=10, fill=None, outline=None, width=2):
    d.rounded_rectangle([int(v) for v in box], radius=r, fill=fill, outline=outline, width=int(width))


def arrow_down(d, x, y1, y2, color=(150, 158, 170)):
    d.line([(x, y1), (x, y2)], fill=color, width=2)
    d.polygon([(x - 5, y2 - 7), (x + 5, y2 - 7), (x, y2)], fill=color)


# ───────────────────────── 第 1 页：分层架构 ─────────────────────────
def page_layers():
    img = Image.new("RGB", (W, H), BG)
    d = ImageDraw.Draw(img)

    text(d, (48, 40), "Prism 框架能力全景 · 分层架构", 30, INK)
    text(d, (48, 84), "只允许向上依赖；每一层的拦截由 archtest 用 go list -deps 断言", 17, MUTED)

    # 左侧分层栈
    x, w = 48, 700
    top, bh, gap = 128, 92, 10
    for i, (lb, name, pkg, desc, rule, fill, stroke) in enumerate(LAYER):
        y = top + (len(LAYER) - 1 - i) * (bh + gap)
        rounded(d, (x, y, x + w, y + bh), 10, fill, stroke, 1.6)
        text(d, (x + 16, y + 8), lb, 15, stroke)
        text(d, (x + 52, y + 6), name, 20, INK)
        text(d, (x + 52, y + 32), pkg, 15, stroke)
        text(d, (x + 52, y + 54), desc, 14, INK)
        text(d, (x + 52, y + 74), "边界：" + rule, 13, MUTED)
        if i < len(LAYER) - 1:
            arrow_down(d, x + 9, y, y + bh + gap)

    text(d, (x, top + len(LAYER) * (bh + gap) + 6), "▲ 依赖方向：上层依赖下层，下层不认识上层", 15, MUTED)

    # 右侧：可选基础设施 + 生成链 + 业务模型
    rx = 800
    rounded(d, (rx, 130, rx + 660, 300), 10, (255, 255, 255), LINE, 1.4)
    text(d, (rx + 18, 146), "可选基础设施（与通信栈平行，双向零耦合）", 18, INK)
    for j, (nm, desc) in enumerate([
        ("pkg/cache", "分片锁 + TTL + 惰性过期"),
        ("pkg/db", "SQLite + 事务 + 慢查询日志"),
    ]):
        y = 186 + j * 52
        rounded(d, (rx + 18, y, rx + 640, y + 42), 8, (243, 244, 246), LINE, 1.2)
        text(d, (rx + 30, y + 11), nm, 16, (55, 65, 81))
        text(d, (rx + 190, y + 12), desc, 15, MUTED)
    text(d, (rx + 18, 272), "通信核心不得 import 它们；它们也不得反向依赖通信核心", 14, MUTED)

    rounded(d, (rx, 320, rx + 660, 500), 10, (255, 255, 255), LINE, 1.4)
    text(d, (rx + 18, 336), "生成链（L5 内部，一次 gen 的四个阶段）", 18, INK)
    stages = ["契约 TOML", "IR", "CodecDriver", "Emitter", "Sink"]
    bw = 108
    for j, s in enumerate(stages):
        bx = rx + 18 + j * 128
        rounded(d, (bx, 380, bx + bw, 430), 8, (253, 230, 243), (161, 21, 105), 1.3)
        text(d, (bx + bw // 2, 405), s, 14, (161, 21, 105), "mm")
        if j < len(stages) - 1:
            d.line([(bx + bw, 405), (bx + bw + 20, 405)], fill=(161, 21, 105), width=2)
            d.polygon([(bx + bw + 20, 401), (bx + bw + 20, 409), (bx + bw + 27, 405)], fill=(161, 21, 105))
    text(d, (rx + 18, 448), "Emitter 全部纯内存；Sink 是唯一落盘点，覆盖策略随产物而定", 14, MUTED)

    rounded(d, (rx, 520, rx + 660, 720), 10, (255, 255, 255), LINE, 1.4)
    text(d, (rx + 18, 536), "四种业务模型（谁发起 × 要不要回）", 18, INK)
    models = [
        ("send-recv", "本端发起 · 等应答", "interval 可用"),
        ("send-only", "本端发起 · 不等应答", "interval 可用"),
        ("recv-send", "对端发来 · 要回", "interval 禁止"),
        ("recv-only", "对端发来 · 不回", "interval 禁止"),
    ]
    for j, (nm, desc, itv) in enumerate(models):
        y = 572 + j * 32
        text(d, (rx + 24, y), nm, 16, (30, 58, 158))
        text(d, (rx + 170, y), desc, 15, INK)
        text(d, (rx + 430, y), itv, 15, (22, 101, 52) if "可用" in itv else (161, 21, 105))
    text(d, (rx + 18, 706), "interval 与模型正交：发起端可挂任意多条，各自计时", 14, MUTED)

    rounded(d, (rx, 740, rx + 660, 900), 10, (255, 255, 255), LINE, 1.4)
    text(d, (rx + 18, 756), "线格式 × 传输", 18, INK)
    text(d, (rx + 18, 790), "cmd16    [1B cmd][proto]              seq 无槽位，单命令单在途", 14, INK)
    text(d, (rx + 18, 816), "cmd32    [2B cmd][4B seq][proto]      seq 在帧头，可多路复用", 14, INK)
    text(d, (rx + 18, 842), "envelope Packet + oneof              cmd = 分支字段号", 14, INK)
    text(d, (rx + 18, 872), "传输：tcp://（长度前缀）· udp://（一报文一帧）", 14, MUTED)

    # 底部：红线
    rounded(d, (48, 900, 1452, 1020), 10, (254, 249, 195), (202, 138, 4), 1.4)
    text(d, (66, 918), "三条红线（prism check 强制）", 17, (133, 77, 14))
    text(d, (66, 950), "① services/A 不得 import services/B，跨服务只经 gen/p 的 p.<Service>",
         15, (133, 77, 14))
    text(d, (66, 976), "② gen/p 不得 import services/* 或 gen/boot",
         15, (133, 77, 14))
    text(d, (66, 1000), "③ 生成物只能依赖运行时，运行时不得反向依赖生成物",
         15, (133, 77, 14))

    img.save("docs/capabilities-layers.png")
    print("docs/capabilities-layers.png")


# ───────────────────────── 第 2 页：契约 → 生成物 ─────────────────────────
def page_contract():
    img = Image.new("RGB", (W, H), BG)
    d = ImageDraw.Draw(img)

    text(d, (48, 40), "Prism 关键字 → 生成物映射", 30, INK)
    text(d, (48, 84), "29 个键，5 张表；每个键都能对应到磁盘上的某个产物", 17, MUTED)

    # 左：关键字分组
    groups = [
        ("顶层 · 10 键", (232, 240, 254), (30, 64, 175), [
            "name          服务名 = 目录名 = 包名",
            "listen / dial 端点与角色（tcp / udp，二选一）",
            "proto         协议文件（默认同目录）",
            "codec         线格式（默认 cmd16）",
            "use           复用纯契约（仅 1 层）",
            "reconnect     重拨间隔（默认 2s）",
            "timeout       单次 Call 超时（默认 5s）",
        ]),
        ("[[route]] · 9 键", (243, 232, 255), (91, 33, 182), [
            "from           client / server",
            "req / resp     请求 / 应答消息（省略 resp 即单向）",
            "req_cmd       请求命令号",
            "resp_cmd      应答命令号（有 resp 时必需）",
            "name          生成的方法名（默认 req 去 Req）",
            "bind          身份字段 → reqctx.ToXxx()",
            "bind_method   覆盖身份方法名",
            "interval      周期发送（仅发起端，可多条）",
            "handler       归属文件（默认 default）",
        ]),
        ("[cache] · 4 键", (220, 252, 231), (22, 101, 52), [
            "enabled / shards / ttl / max_entries",
        ]),
        ("[db] · 6 键", (255, 237, 213), (154, 52, 18), [
            "enabled / dsn / log_sql",
            "slow_threshold / busy_timeout / max_read_conns",
        ]),
    ]

    y = 130
    for title, fill, stroke, lines in groups:
        h = 44 + len(lines) * 26
        rounded(d, (48, y, 760, y + h), 10, fill, stroke, 1.5)
        text(d, (66, y + 12), title, 18, stroke)
        for i, ln in enumerate(lines):
            text(d, (66, y + 42 + i * 26), ln, 14, INK)
        y += h + 14

    # 右：产物与归属
    text(d, (810, 122), "生成物（每次 gen 覆盖）", 18, (161, 21, 105))
    gen_items = [
        ("gen/pb/<group>/<group>.pb.go", "protoc 产出的消息代码"),
        ("gen/pb/<group>/prism_pb.go", "命令号常量"),
        ("gen/p/", "p.Log + 跨服务门面 p.<Service>"),
        ("gen/boot/boot.go", "拉起全部服务"),
        ("gen/boot/<svc>/codec.go", "命令表 / 配对表 / 消息工厂"),
        ("gen/boot/<svc>/bind.go", "身份提取 LoginKey"),
        ("gen/boot/<svc>/run.go", "Config + 任务表 + 启停"),
        ("services/<svc>/reqctx/reqctx.go", "ReqCtx + To + ToXxx()"),
        ("services/<svc>/handler/z_handler.go", "统一注册表 Handlers()"),
    ]
    y = 152
    for path, desc in gen_items:
        rounded(d, (810, y, 1452, y + 40), 8, (253, 230, 243), (161, 21, 105), 1)
        text(d, (826, y + 6), path, 14, (161, 21, 105))
        text(d, (826, y + 23), desc, 12, MUTED)
        y += 44

    text(d, (810, y + 10), "手写物（首次生成，之后不覆盖）", 18, (22, 101, 52))
    y += 46
    hand_items = [
        ("services/<svc>/handler/<file>.go", "业务方法，按契约 handler 键拆分"),
        ("services/<svc>/handler/lifecycle.go", "OnStart / OnStop / OnOnline / OnReply"),
        ("services/<svc>/store/store.go", "cache / db 封装（参数改契约后需手同步）"),
        ("services/<svc>/api.go", "对外契约，p.<Service> 的实现方"),
    ]
    for path, desc in hand_items:
        rounded(d, (810, y, 1452, y + 40), 8, (220, 252, 231), (22, 101, 52), 1)
        text(d, (826, y + 6), path, 14, (22, 101, 52))
        text(d, (826, y + 23), desc, 12, MUTED)
        y += 44

    # 底部：拦下的写法
    rounded(d, (48, 940, 1452, 1030), 10, (254, 226, 226), (185, 28, 28), 1.4)
    text(d, (66, 956), "生成期直接拒绝（不是运行时才发现）", 17, (153, 27, 27))
    text(d, (66, 986), "未知键 · 递归 use · 端口冲突 · 重复命令号 · 模型与属性不匹配 · 命令号越界 · bind 字段非 string",
         15, (153, 27, 27))

    img.save("docs/capabilities-contract.png")
    print("docs/capabilities-contract.png")


page_layers()
page_contract()
