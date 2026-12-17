# API 参考
按模型在广场中列出的协议选择接口。下方参数、请求和响应示例供应用集成时查阅，具体可用性以账户和模型为准。
## 模型
- [原生OpenAI格式](/docs/zh-CN/api/ai-model/models/list/listmodels/) — GET /v1/models
## 对话
- [ChatCompletions格式](/docs/zh-CN/api/ai-model/chat/openai/createchatcompletion/) — POST /v1/chat/completions
- [Responses格式](/docs/zh-CN/api/ai-model/chat/openai/createresponse/) — POST /v1/responses
- [原生Claude格式](/docs/zh-CN/api/ai-model/chat/createmessage/) — POST /v1/messages
- [Gemini文本聊天](/docs/zh-CN/api/ai-model/chat/gemini/geminirelayv1beta/) — POST /v1beta/models/{model}:generateContent
## 向量与重排
- [原生OpenAI格式](/docs/zh-CN/api/ai-model/embeddings/createembedding/) — POST /v1/embeddings
- [文档重排序](/docs/zh-CN/api/ai-model/rerank/creatererank/) — POST /v1/rerank
## 图像
- [生成图像](/docs/zh-CN/api/ai-model/images/openai/post-v1-images-generations/) — POST /v1/images/generations/
- [编辑图像](/docs/zh-CN/api/ai-model/images/openai/post-v1-images-edits/) — POST /v1/images/edits/
- [生成图像](/docs/zh-CN/api/ai-model/images/qwen/createimage/) — POST /v1/images/generations
- [编辑图像](/docs/zh-CN/api/ai-model/images/qwen/editimage/) — POST /v1/images/edits
## 音频
- [文本转语音](/docs/zh-CN/api/ai-model/audio/openai/createspeech/) — POST /v1/audio/speech
- [音频转录](/docs/zh-CN/api/ai-model/audio/openai/createtranscription/) — POST /v1/audio/transcriptions
- [音频翻译](/docs/zh-CN/api/ai-model/audio/openai/createtranslation/) — POST /v1/audio/translations
## 视频
- [创建视频生成任务](/docs/zh-CN/api/ai-model/videos/createvideogeneration/) — POST /v1/video/generations
- [获取视频生成任务状态](/docs/zh-CN/api/ai-model/videos/getvideogeneration/) — GET /v1/video/generations/{task_id}
