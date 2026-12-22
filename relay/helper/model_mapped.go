package helper

import (
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
)

func ModelMappedHelper(c *gin.Context, info *relaycommon.RelayInfo, request dto.Request) error {
	if info.ChannelMeta == nil {
		info.ChannelMeta = &relaycommon.ChannelMeta{}
	}

	mapped, err := model.CurrentModelVisibility().ResolveModelMapping(info.OriginModelName, info.UserGroup, c.GetString("model_mapping"))
	if err != nil {
		return err
	}
	if mapped != info.OriginModelName {
		info.IsModelMapped = true
		info.UpstreamModelName = mapped
	}

	if request != nil {
		request.SetModelName(info.UpstreamModelName)
	}
	return nil
}
