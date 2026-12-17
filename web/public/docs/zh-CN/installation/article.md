# 连接你的应用
将兼容 OpenAI 的客户端 Base URL 设为 https://llm.nubase.cn/v1，并从服务端环境变量读取 API 密钥。
先请求模型列表，检查认证是否成功，再从返回结果中选择适合任务的模型 ID。
```
curl --fail-with-body https://llm.nubase.cn/v1/models \
  -H "Authorization: Bearer ${NUBASE_API_KEY}"
```
- [发送第一个请求](/docs/zh-CN/guide/feature-guide/user/quick-start/) — 把示例中的 MODEL_ID 替换为账户可用且支持对话的模型 ID，并确认已设置 NUBASE_API_KEY。
- [API 密钥](/docs/zh-CN/guide/feature-guide/user/token/) — 从控制台的「API 密钥」为应用创建密钥。测试与生产环境分别使用密钥，便于核对用量和独立轮换。
[打开游乐场](https://llm.nubase.cn/playground)
