# 音频转录
按模型在广场中列出的协议选择接口。下方参数、请求和响应示例供应用集成时查阅，具体可用性以账户和模型为准。
将音频转换为文本
**POST**`/v1/audio/transcriptions`
## [身份验证](#authorization)
BearerAuth
AuthorizationBearer <token>使用 Bearer Token 认证。
格式: `Authorization: Bearer sk-xxxxxx`
In: `header`
## [请求体](#request-body)
multipart/form-data
file*file音频文件
Format`binary`model*stringlanguage?stringISO-639-1 语言代码
prompt?stringresponse_format?string默认`"json"`Value in`"json" | "text" | "srt" | "verbose_json" | "vtt"`temperature?numbertimestamp_granularities?array<string>
## [响应体](#response-body)
### 200
application/json
```
curl -H "Authorization: Bearer ${NUBASE_API_KEY}" -X POST "https://llm.nubase.cn/v1/audio/transcriptions" \
  -F file="string" \
  -F model="whisper-1"
```
```
{
  "text": "string"
}
```
## OpenAPI 规范
查看规范
```
{
  "openapi": "3.1.0",
  "info": {
    "title": "音频转录",
    "version": "1.0.0",
    "description": "将音频转换为文本"
  },
  "tags": [
    {
      "name": "音频（Audio）/原生OpenAI格式"
    }
  ],
  "components": {
    "securitySchemes": {
      "BearerAuth": {
        "type": "http",
        "scheme": "bearer",
        "description": "使用 Bearer Token 认证。\n格式: `Authorization: Bearer sk-xxxxxx`\n"
      }
    }
  },
  "paths": {
    "/v1/audio/transcriptions": {
      "post": {
        "tags": [
          "音频（Audio）/原生OpenAI格式"
        ],
        "summary": "音频转录",
        "description": "将音频转换为文本",
        "operationId": "createtranscription",
        "parameters": [],
        "requestBody": {
          "required": true,
          "content": {
            "multipart/form-data": {
              "schema": {
                "type": "object",
                "properties": {
                  "file": {
                    "type": "string",
                    "format": "binary",
                    "description": "音频文件"
                  },
                  "model": {
                    "type": "string",
                    "examples": [
                      "whisper-1"
                    ]
                  },
                  "language": {
                    "type": "string",
                    "description": "ISO-639-1 语言代码"
                  },
                  "prompt": {
                    "type": "string"
                  },
                  "response_format": {
                    "type": "string",
                    "enum": [
                      "json",
                      "text",
                      "srt",
                      "verbose_json",
                      "vtt"
                    ],
                    "default": "json"
                  },
                  "temperature": {
                    "type": "number"
                  },
                  "timestamp_granularities": {
                    "type": "array",
                    "items": {
                      "type": "string",
                      "enum": [
                        "word",
                        "segment"
                      ]
                    }
                  }
                },
                "required": [
                  "file",
                  "model"
                ]
              }
            }
          }
        },
        "security": [
          {
            "BearerAuth": []
          }
        ],
        "responses": {
          "200": {
            "description": "成功转录",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "text": {
                      "type": "string"
                    }
                  },
                  "x-apifox-orders": [
                    "text"
                  ]
                }
              }
            }
          }
        }
      }
    }
  }
}
```
