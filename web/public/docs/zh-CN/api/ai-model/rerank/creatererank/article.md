# 文档重排序
按模型在广场中列出的协议选择接口。下方参数、请求和响应示例供应用集成时查阅，具体可用性以账户和模型为准。
根据查询对文档列表进行相关性重排序
**POST**`/v1/rerank`
## [身份验证](#authorization)
BearerAuth
AuthorizationBearer <token>使用 Bearer Token 认证。
格式: `Authorization: Bearer sk-xxxxxx`
In: `header`
## [请求体](#request-body)
application/json
model*stringquery*string查询文本
documents*array<string | object>要重排序的文档列表
top_n?integer返回前 N 个结果
return_documents?boolean默认`false`
## [响应体](#response-body)
### 200
application/json
```
curl -H "Authorization: Bearer ${NUBASE_API_KEY}" -X POST "https://llm.nubase.cn/v1/rerank" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "rerank-english-v2.0",
    "query": "string",
    "documents": [
      "string"
    ]
  }'
```
```
{
  "id": "string",
  "results": [
    {
      "index": 0,
      "relevance_score": 0,
      "document": {}
    }
  ],
  "meta": {}
}
```
## OpenAPI 规范
查看规范
```
{
  "openapi": "3.1.0",
  "info": {
    "title": "文档重排序",
    "version": "1.0.0",
    "description": "根据查询对文档列表进行相关性重排序"
  },
  "tags": [
    {
      "name": "重排序（Rerank）"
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
    "/v1/rerank": {
      "post": {
        "tags": [
          "重排序（Rerank）"
        ],
        "summary": "文档重排序",
        "description": "根据查询对文档列表进行相关性重排序",
        "operationId": "creatererank",
        "parameters": [],
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "required": [
                  "model",
                  "query",
                  "documents"
                ],
                "properties": {
                  "model": {
                    "type": "string",
                    "examples": [
                      "rerank-english-v2.0"
                    ]
                  },
                  "query": {
                    "type": "string",
                    "description": "查询文本"
                  },
                  "documents": {
                    "type": "array",
                    "items": {
                      "oneOf": [
                        {
                          "type": "string"
                        },
                        {
                          "type": "object",
                          "properties": {},
                          "x-apifox-orders": []
                        }
                      ]
                    },
                    "description": "要重排序的文档列表"
                  },
                  "top_n": {
                    "type": "integer",
                    "description": "返回前 N 个结果"
                  },
                  "return_documents": {
                    "type": "boolean",
                    "default": false
                  }
                },
                "x-apifox-orders": [
                  "model",
                  "query",
                  "documents",
                  "top_n",
                  "return_documents"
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
            "description": "成功重排序",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "id": {
                      "type": "string"
                    },
                    "results": {
                      "type": "array",
                      "items": {
                        "type": "object",
                        "properties": {
                          "index": {
                            "type": "integer"
                          },
                          "relevance_score": {
                            "type": "number"
                          },
                          "document": {
                            "type": "object",
                            "properties": {},
                            "x-apifox-orders": []
                          }
                        },
                        "x-apifox-orders": [
                          "index",
                          "relevance_score",
                          "document"
                        ]
                      }
                    },
                    "meta": {
                      "type": "object",
                      "properties": {},
                      "x-apifox-orders": []
                    }
                  },
                  "x-apifox-orders": [
                    "id",
                    "results",
                    "meta"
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
