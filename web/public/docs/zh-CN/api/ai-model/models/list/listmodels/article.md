# 原生OpenAI格式
按模型在广场中列出的协议选择接口。下方参数、请求和响应示例供应用集成时查阅，具体可用性以账户和模型为准。
获取当前可用的模型列表。
根据请求头自动识别返回格式：
- 包含 `x-api-key` 和 `anthropic-version` 头时返回 Anthropic 格式
- 包含 `x-goog-api-key` 头或 `key` 查询参数时返回 Gemini 格式
- 其他情况返回 OpenAI 格式
**GET**`/v1/models`
## [身份验证](#authorization)
BearerAuth
AuthorizationBearer <token>使用 Bearer Token 认证。
格式: `Authorization: Bearer sk-xxxxxx`
In: `header`
## [Query Parameters](#query-parameters)
key?stringGoogle API Key (用于 Gemini 格式)
## [Header Parameters](#header-parameters)
x-api-key?stringAnthropic API Key (用于 Claude 格式)
anthropic-version?stringAnthropic API 版本
x-goog-api-key?stringGoogle API Key (用于 Gemini 格式)
## [响应体](#response-body)
### 200
application/json
### 401
application/json
```
curl -H "Authorization: Bearer ${NUBASE_API_KEY}" -X GET "https://llm.nubase.cn/v1/models"
```
```
{
  "object": "list",
  "data": [
    {
      "id": "gpt-4",
      "object": "model",
      "created": 0,
      "owned_by": "openai"
    }
  ]
}
```
```
{
  "error": {
    "message": "string",
    "type": "string",
    "param": "string",
    "code": "string"
  }
}
```
## OpenAPI 规范
查看规范
```
{
  "openapi": "3.1.0",
  "info": {
    "title": "原生OpenAI格式",
    "version": "1.0.0",
    "description": "获取当前可用的模型列表。\n\n根据请求头自动识别返回格式：\n- 包含 `x-api-key` 和 `anthropic-version` 头时返回 Anthropic 格式\n- 包含 `x-goog-api-key` 头或 `key` 查询参数时返回 Gemini 格式\n- 其他情况返回 OpenAI 格式\n"
  },
  "tags": [
    {
      "name": "模型（Models）/列出模型"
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
    "/v1/models": {
      "get": {
        "tags": [
          "模型（Models）/列出模型"
        ],
        "summary": "原生OpenAI格式",
        "description": "获取当前可用的模型列表。\n\n根据请求头自动识别返回格式：\n- 包含 `x-api-key` 和 `anthropic-version` 头时返回 Anthropic 格式\n- 包含 `x-goog-api-key` 头或 `key` 查询参数时返回 Gemini 格式\n- 其他情况返回 OpenAI 格式\n",
        "operationId": "listmodels",
        "parameters": [
          {
            "name": "key",
            "in": "query",
            "required": false,
            "description": "Google API Key (用于 Gemini 格式)",
            "schema": {
              "type": "string"
            }
          },
          {
            "name": "x-api-key",
            "in": "header",
            "required": false,
            "description": "Anthropic API Key (用于 Claude 格式)",
            "schema": {
              "type": "string"
            }
          },
          {
            "name": "anthropic-version",
            "in": "header",
            "required": false,
            "description": "Anthropic API 版本",
            "schema": {
              "type": "string",
              "examples": [
                "2023-06-01"
              ]
            }
          },
          {
            "name": "x-goog-api-key",
            "in": "header",
            "required": false,
            "description": "Google API Key (用于 Gemini 格式)",
            "schema": {
              "type": "string"
            }
          }
        ],
        "security": [
          {
            "BearerAuth": []
          }
        ],
        "responses": {
          "200": {
            "description": "成功获取模型列表",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "object": {
                      "type": "string",
                      "examples": [
                        "list"
                      ]
                    },
                    "data": {
                      "type": "array",
                      "items": {
                        "type": "object",
                        "properties": {
                          "id": {
                            "type": "string",
                            "description": "模型 ID",
                            "examples": [
                              "gpt-4"
                            ]
                          },
                          "object": {
                            "type": "string",
                            "description": "对象类型",
                            "examples": [
                              "model"
                            ]
                          },
                          "created": {
                            "type": "integer",
                            "description": "创建时间戳"
                          },
                          "owned_by": {
                            "type": "string",
                            "description": "模型所有者",
                            "examples": [
                              "openai"
                            ]
                          }
                        },
                        "x-apifox-orders": [
                          "id",
                          "object",
                          "created",
                          "owned_by"
                        ]
                      }
                    }
                  },
                  "x-apifox-orders": [
                    "object",
                    "data"
                  ]
                }
              }
            }
          },
          "401": {
            "description": "认证失败",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "error": {
                      "type": "object",
                      "properties": {
                        "message": {
                          "type": "string",
                          "description": "错误信息"
                        },
                        "type": {
                          "type": "string",
                          "description": "错误类型"
                        },
                        "param": {
                          "type": [
                            "string",
                            "null"
                          ],
                          "description": "相关参数"
                        },
                        "code": {
                          "type": [
                            "string",
                            "null"
                          ],
                          "description": "错误代码"
                        }
                      },
                      "x-apifox-orders": [
                        "message",
                        "type",
                        "param",
                        "code"
                      ]
                    }
                  },
                  "x-apifox-orders": [
                    "error"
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
