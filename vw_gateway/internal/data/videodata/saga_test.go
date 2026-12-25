package videodata

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/dtm-labs/dtm/client/dtmgrpc/dtmgpb"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/emptypb"
	"vw_gateway/internal/conf"
	userinfo "vw_user/api/v1/userinfo"
	interact "vw_video/api/v1/interact"
	videoinfo "vw_video/api/v1/videoinfo"
)

type testCoordinator struct {
	dtmgpb.UnimplementedDtmServer
	received chan *dtmgpb.DtmRequest
}

// Submit 记录实际 gRPC 提交请求，供调用方检查分支地址。
func (s testCoordinator) Submit(_ context.Context, req *dtmgpb.DtmRequest) (*emptypb.Empty, error) {
	s.received <- req
	return &emptypb.Empty{}, nil
}

type sagaStatusClient struct {
	interact.VideoInteractClient
}

// GetUserVideoStatus 返回可发起点赞或投贝壳的初始状态。
func (sagaStatusClient) GetUserVideoStatus(context.Context, *interact.GetUserVideoStatusReq, ...grpc.CallOption) (*interact.GetUserVideoStatusResp, error) {
	return &interact.GetUserVideoStatusResp{}, nil
}

type sagaPublisherClient struct {
	videoinfo.VideoInfoClient
}

// GetPublisherIdByVideoId 返回本测试中视频的发布者。
func (sagaPublisherClient) GetPublisherIdByVideoId(context.Context, *videoinfo.GetPublisherIdByVideoIdReq, ...grpc.CallOption) (*videoinfo.GetPublisherIdByVideoIdResp, error) {
	return &videoinfo.GetPublisherIdByVideoIdResp{PublisherId: 13}, nil
}

// TestSagaUsesServiceEndpoints 验证网关向指定协调器提交点赞和投贝壳 Saga，分支使用配置的稳定 Service 地址。
func TestSagaUsesServiceEndpoints(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := grpc.NewServer()
	t.Cleanup(server.Stop)
	received := make(chan *dtmgpb.DtmRequest, 2)
	dtmgpb.RegisterDtmServer(server, testCoordinator{received: received})
	go func() { _ = server.Serve(listener) }()

	const user = "vw-user.videoweb.svc.cluster.local:9001"
	const video = "vw-video.videoweb.svc.cluster.local:9002"
	endpoints, err := NewSagaEndpoints(&conf.DTM{DtmConfig: &conf.DTM_Config{
		Target: listener.Addr().String(), UserEndpoint: user, VideoEndpoint: video,
	}})
	require.NoError(t, err)
	data, cleanup, err := NewData(log.DefaultLogger, sagaPublisherClient{}, nil, sagaStatusClient{}, nil, nil, endpoints)
	require.NoError(t, err)
	t.Cleanup(cleanup)
	repo := NewInteractRepo(data, log.DefaultLogger)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = repo.UpvoteVideo(ctx, 7, 11)
	require.NoError(t, err)
	require.NoError(t, repo.ThrowShells(ctx, 7, 11, 1))
	expected := [][]map[string]string{
		{
			{"action": video + interact.VideoInteract_VideoUpvote_FullMethodName, "compensate": video + interact.VideoInteract_VideoUpvoteRevert_FullMethodName},
			{"action": user + userinfo.Userinfo_UpdateUserCntLikes_FullMethodName, "compensate": user + userinfo.Userinfo_UpdateUserCntLikesRevert_FullMethodName},
			{"action": video + interact.VideoInteract_SetUserVideoStatus_FullMethodName, "compensate": video + interact.VideoInteract_SetUserVideoStatusRevert_FullMethodName},
		},
		{
			{"action": user + userinfo.Userinfo_UpdateUserShells_FullMethodName, "compensate": user + userinfo.Userinfo_UpdateUserShellsRevert_FullMethodName},
			{"action": video + interact.VideoInteract_VideoThrowShells_FullMethodName, "compensate": video + interact.VideoInteract_VideoThrowShellsRevert_FullMethodName},
			{"action": video + interact.VideoInteract_SetUserVideoStatus_FullMethodName, "compensate": video + interact.VideoInteract_SetUserVideoStatusRevert_FullMethodName},
		},
	}
	for _, want := range expected {
		req := <-received
		require.Equal(t, "saga", req.GetTransType())
		require.NotEmpty(t, req.GetGid())
		require.True(t, req.GetTransOptions().GetWaitResult())
		require.Len(t, req.GetBinPayloads(), 3)
		var got []map[string]string
		require.NoError(t, json.Unmarshal([]byte(req.GetSteps()), &got))
		require.Equal(t, want, got)
	}
}

// TestSagaEndpointsRejectsInvalidConfig 验证缺少分支地址或误用带 scheme 的旧配置会在启动装配时报告错误。
func TestSagaEndpointsRejectsInvalidConfig(t *testing.T) {
	_, err := NewSagaEndpoints(&conf.DTM{DtmConfig: &conf.DTM_Config{
		Target: "discovery:///dtm", UserEndpoint: "vw-user:9001", VideoEndpoint: "vw-video:9002",
	}})
	require.ErrorContains(t, err, "dtm.dtm_config.target")

	_, err = NewSagaEndpoints(&conf.DTM{DtmConfig: &conf.DTM_Config{
		Target: "dtm:36790", UserEndpoint: "vw-user:9001",
	}})
	require.ErrorContains(t, err, "dtm.dtm_config.video_endpoint")
}
