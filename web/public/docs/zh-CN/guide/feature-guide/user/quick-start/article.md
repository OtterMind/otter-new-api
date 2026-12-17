# 发送第一个请求
把示例中的 MODEL_ID 替换为账户可用且支持对话的模型 ID，并确认已设置 NUBASE_API_KEY。
```
curl --fail-with-body https://llm.nubase.cn/v1/chat/completions \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer ${NUBASE_API_KEY}" \
  -d '{"model":"MODEL_ID","messages":[{"role":"user","content":"Hello"}]}'
```
成功后查看响应中的文本，并在使用日志中核对本次调用。也可以先在游乐场测试同一个模型。
- [用量与日志](/docs/zh-CN/guide/feature-guide/user/log/) — 在使用日志中选择调用发生的时间范围，按模型或密钥缩小范围，核对状态、用量和费用。
- [调用故障排查](/docs/zh-CN/guide/feature-guide/user/faq/) — 排查一次失败调用时，记录请求时间、模型 ID、HTTP 状态码，以及响应中提供的请求 ID。联系支持时请隐去密钥和业务数据。
[打开游乐场](https://llm.nubase.cn/playground)
