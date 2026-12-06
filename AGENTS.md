# 雨の广告杀手

1. 用法、命令和检测思路见 `README.md`。
2. 检测时机、管理员保护和消息清理见 `docs/detection-and-cleanup.md`。
3. 所有机器人共用一份 PostgreSQL 词库。封禁、白名单和设置仍按机器人分开。缓存只在进程内存里。不要配 MySQL 或 Redis。
