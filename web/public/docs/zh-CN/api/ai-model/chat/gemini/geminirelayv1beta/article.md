# Gemini文本聊天
按模型在广场中列出的协议选择接口。下方参数、请求和响应示例供应用集成时查阅，具体可用性以账户和模型为准。
代理 Gemini API 请求。
路径格式: `/v1beta/models/{model_name}:{action}`
例如:
- `/v1beta/models/gemini-2.5-pro:generateContent`
- `/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse`
**POST**`/v1beta/models/{model}:generateContent`
## [身份验证](#authorization)
BearerAuth
AuthorizationBearer <token>使用 Bearer Token 认证。
格式: `Authorization: Bearer sk-xxxxxx`
In: `header`
## [Path Parameters](#path-parameters)
model*string模型名称
## [请求体](#request-body)
application/json
contents?array<object>generationConfig?objectsafetySettings?array<object>tools?array<object>systemInstruction?object
## [响应体](#response-body)
### 200
application/json
```
curl -X POST "https://llm.nubase.cn/v1beta/models/string:generateContent" \
  -H "Content-Type: application/json" \
  -d '{}'
```
```
{
  "candidates": [
    {
      "content": {
        "role": "string",
        "parts": [
          {}
        ]
      },
      "finishReason": "string",
      "safetyRatings": [
        {}
      ]
    }
  ],
  "usageMetadata": {
    "promptTokenCount": 0,
    "candidatesTokenCount": 0,
    "totalTokenCount": 0
  }
}
```
## OpenAPI 规范
查看规范
```
{
  "openapi": "3.1.0",
  "info": {
    "title": "Gemini文本聊天",
    "version": "1.0.0",
    "description": "代理 Gemini API 请求。\n路径格式: `/v1beta/models/{model_name}:{action}`\n\n例如:\n- `/v1beta/models/gemini-2.5-pro:generateContent`\n- `/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse`\n"
  },
  "tags": [
    {
      "name": "聊天（Chat）/原生Gemini格式"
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
    "/v1beta/models/{model}:generateContent": {
      "post": {
        "tags": [
          "聊天（Chat）/原生Gemini格式"
        ],
        "summary": "Gemini文本聊天",
        "description": "代理 Gemini API 请求。\n路径格式: `/v1beta/models/{model_name}:{action}`\n\n例如:\n- `/v1beta/models/gemini-2.5-pro:generateContent`\n- `/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse`\n",
        "operationId": "geminirelayv1beta",
        "parameters": [
          {
            "name": "model",
            "in": "path",
            "required": true,
            "description": "模型名称",
            "schema": {
              "type": "string"
            }
          }
        ],
        "requestBody": {
          "required": false,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "properties": {
                  "contents": {
                    "type": "array",
                    "items": {
                      "type": "object",
                      "properties": {
                        "role": {
                          "type": "string",
                          "enum": [
                            "user",
                            "model"
                          ]
                        },
                        "parts": {
                          "type": "array",
                          "items": {
                            "type": "object",
                            "properties": {
                              "text": {
                                "type": "string"
                              },
                              "inlineData": {
                                "type": "object",
                                "properties": {
                                  "mimeType": {
                                    "type": "string"
                                  },
                                  "data": {
                                    "type": "string"
                                  }
                                },
                                "x-apifox-orders": [
                                  "mimeType",
                                  "data"
                                ]
                              }
                            },
                            "x-apifox-orders": [
                              "text",
                              "inlineData"
                            ]
                          }
                        }
                      },
                      "x-apifox-orders": [
                        "role",
                        "parts"
                      ]
                    }
                  },
                  "generationConfig": {
                    "type": "object",
                    "properties": {
                      "temperature": {
                        "type": "number"
                      },
                      "topP": {
                        "type": "number"
                      },
                      "topK": {
                        "type": "integer"
                      },
                      "maxOutputTokens": {
                        "type": "integer"
                      },
                      "stopSequences": {
                        "type": "array",
                        "items": {
                          "type": "string"
                        }
                      }
                    },
                    "x-apifox-orders": [
                      "temperature",
                      "topP",
                      "topK",
                      "maxOutputTokens",
                      "stopSequences"
                    ]
                  },
                  "safetySettings": {
                    "type": "array",
                    "items": {
                      "type": "object",
                      "properties": {
                        "category": {
                          "type": "string"
                        },
                        "threshold": {
                          "type": "string"
                        }
                      },
                      "x-apifox-orders": [
                        "category",
                        "threshold"
                      ]
                    }
                  },
                  "tools": {
                    "type": "array",
                    "items": {
                      "type": "object",
                      "properties": {},
                      "x-apifox-orders": []
                    }
                  },
                  "systemInstruction": {
                    "type": "object",
                    "properties": {
                      "parts": {
                        "type": "array",
                        "items": {
                          "type": "object",
                          "properties": {},
                          "x-apifox-orders": []
                        }
                      }
                    },
                    "x-apifox-orders": [
                      "parts"
                    ]
                  }
                },
                "x-apifox-orders": [
                  "contents",
                  "generationConfig",
                  "safetySettings",
                  "tools",
                  "systemInstruction"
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
            "description": "成功",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "candidates": {
                      "type": "array",
                      "items": {
                        "type": "object",
                        "properties": {
                          "content": {
                            "type": "object",
                            "properties": {
                              "role": {
                                "type": "string"
                              },
                              "parts": {
                                "type": "array",
                                "items": {
                                  "type": "object",
                                  "properties": {},
                                  "x-apifox-orders": []
                                }
                              }
                            },
                            "x-apifox-orders": [
                              "role",
                              "parts"
                            ]
                          },
                          "finishReason": {
                            "type": "string"
                          },
                          "safetyRatings": {
                            "type": "array",
                            "items": {
                              "type": "object",
                              "properties": {},
                              "x-apifox-orders": []
                            }
                          }
                        },
                        "x-apifox-orders": [
                          "content",
                          "finishReason",
                          "safetyRatings"
                        ]
                      }
                    },
                    "usageMetadata": {
                      "type": "object",
                      "properties": {
                        "promptTokenCount": {
                          "type": "integer"
                        },
                        "candidatesTokenCount": {
                          "type": "integer"
                        },
                        "totalTokenCount": {
                          "type": "integer"
                        }
                      },
                      "x-apifox-orders": [
                        "promptTokenCount",
                        "candidatesTokenCount",
                        "totalTokenCount"
                      ]
                    }
                  },
                  "x-apifox-orders": [
                    "candidates",
                    "usageMetadata"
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
