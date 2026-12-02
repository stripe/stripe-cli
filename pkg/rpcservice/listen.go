package rpcservice

import (
	"context"
	"net/http"

	log "github.com/sirupsen/logrus"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/stripe/stripe-cli/pkg/errorcategory"
	"github.com/stripe/stripe-cli/pkg/proxy"
	"github.com/stripe/stripe-cli/pkg/stripe"
	"github.com/stripe/stripe-cli/pkg/websocket"
	"github.com/stripe/stripe-cli/rpc"
)

const (
	webhooksWebSocketFeature     = "webhooks"
	destinationsWebSocketFeature = "v2_events"
)

var httpMethodMap = map[string]rpc.ListenResponse_EndpointResponse_Data_HttpMethod{
	http.MethodDelete: rpc.ListenResponse_EndpointResponse_Data_HTTP_METHOD_DELETE,
	http.MethodGet:    rpc.ListenResponse_EndpointResponse_Data_HTTP_METHOD_GET,
	http.MethodPost:   rpc.ListenResponse_EndpointResponse_Data_HTTP_METHOD_POST,
}

// IProxy enables mocking a proxy object in tests
type IProxy interface {
	Run(context.Context) error
}

var createProxy = func(ctx context.Context, cfg *proxy.Config) (IProxy, error) {
	return proxy.Init(ctx, cfg)
}

// Listen returns a stream of webhook events and forwards them to a local endpoint
func (srv *RPCService) Listen(req *rpc.ListenRequest, stream rpc.StripeCLI_ListenServer) error {
	deviceName, err := srv.cfg.UserCfg.Profile.GetDeviceName()
	if err != nil {
		return status.Error(codes.Unauthenticated, err.Error())
	}

	creds, err := srv.cfg.UserCfg.Profile.ResolveCredentials(req.Live)
	if err != nil {
		return status.Error(codes.Unauthenticated, err.Error())
	}
	client, err := stripe.NewClient(stripe.DefaultAPIBaseURL, stripe.WithCredentials(creds))
	if err != nil {
		return status.Error(codes.Internal, err.Error())
	}

	accountID, _ := srv.cfg.UserCfg.Profile.GetAccountID()

	logger := log.StandardLogger()
	proxyVisitor := createProxyVisitor(&stream)
	proxyOutCh := make(chan websocket.IElement)

	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()

	p, err := createProxy(ctx, &proxy.Config{
		Client:                client,
		DeviceName:            deviceName,
		ForwardURL:            req.ForwardTo,
		ForwardThinURL:        req.ForwardThinTo,
		ForwardThinConnectURL: req.ForwardThinConnectTo,
		ForwardHeaders:        req.Headers,
		ForwardConnectURL:     req.ForwardConnectTo,
		ForwardConnectHeaders: req.ConnectHeaders,
		UseConfiguredWebhooks: req.UseConfiguredWebhooks,
		WebSocketFeatures:     getFeatures(req),
		UseLatestAPIVersion:   req.Latest,
		SkipVerify:            req.SkipVerify,
		Log:                   logger,
		Events:                req.Events,
		ThinEvents:            req.ThinEvents,
		OutCh:                 proxyOutCh,
		LoggedInAccountID:     accountID,

		// Hidden for debugging
		NoWSS: false,
	})

	if err != nil {
		return err
	}
	go p.Run(ctx)

	for {
		select {
		case e := <-proxyOutCh:
			err := e.Accept(proxyVisitor)
			if err != nil {
				return err
			}
		case <-stream.Context().Done():
			return stream.Context().Err()
		}
	}
}

func createProxyVisitor(stream *rpc.StripeCLI_ListenServer) *websocket.Visitor {
	return &websocket.Visitor{
		VisitError: func(ee websocket.ErrorElement) error {
			switch ee.Error.(type) {
			case proxy.FailedToPostError, proxy.FailedToReadResponseError:
				// These errors shouldn't end the stream
				(*stream).Send(buildEndpointResponseErrorResp(ee.Error))
				return nil
			default:
				return ee.Error
			}
		},
		VisitData: func(de websocket.DataElement) error {
			switch data := de.Data.(type) {
			case proxy.StripeEvent:
				resp, err := buildStripeEventResp(&data)
				if err != nil {
					return err
				}
				(*stream).Send(resp)
				return nil
			case proxy.V2EventPayload:
				resp, err := buildStripeV2EventResp(&data)
				if err != nil {
					return err
				}
				(*stream).Send(resp)
				return nil
			case proxy.EndpointResponse:
				resp, err := buildEndpointResponseResp(&data)
				if err != nil {
					return err
				}
				(*stream).Send(resp)
				return nil
			default:
				return errorcategory.Errorf(errorcategory.Internal, "VisitData received unexpected type for DataElement, got %T", de)
			}
		},
		VisitStatus: func(se websocket.StateElement) error {
			(*stream).Send(buildStateResponse(se))
			return nil
		},
	}
}

func buildEndpointResponseResp(raw *proxy.EndpointResponse) (*rpc.ListenResponse, error) {
	if raw.Event != nil {
		return &rpc.ListenResponse{
			Content: &rpc.ListenResponse_EndpointResponse_{
				EndpointResponse: &rpc.ListenResponse_EndpointResponse{
					Content: &rpc.ListenResponse_EndpointResponse_Data_{
						Data: &rpc.ListenResponse_EndpointResponse_Data{
							EventId:    raw.Event.ID,
							HttpMethod: getRPCMethodFromRequestMethod(raw.Resp.Request.Method),
							Status:     int64(raw.Resp.StatusCode),
							Url:        raw.Resp.Request.URL.String(),
						},
					},
				},
			},
		}, nil
	} else if raw.V2Event != nil {
		return &rpc.ListenResponse{
			Content: &rpc.ListenResponse_EndpointResponse_{
				EndpointResponse: &rpc.ListenResponse_EndpointResponse{
					Content: &rpc.ListenResponse_EndpointResponse_Data_{
						Data: &rpc.ListenResponse_EndpointResponse_Data{
							EventId:    raw.Event.ID,
							HttpMethod: getRPCMethodFromRequestMethod(raw.Resp.Request.Method),
							Status:     int64(raw.Resp.StatusCode),
							Url:        raw.Resp.Request.URL.String(),
						},
					},
				},
			},
		}, nil
	}
	return nil, errorcategory.Errorf(errorcategory.API, "received unexpected endpoint response")
}

func buildEndpointResponseErrorResp(raw error) *rpc.ListenResponse {
	return &rpc.ListenResponse{
		Content: &rpc.ListenResponse_EndpointResponse_{
			EndpointResponse: &rpc.ListenResponse_EndpointResponse{
				Content: &rpc.ListenResponse_EndpointResponse_Error{
					Error: raw.Error(),
				},
			},
		},
	}
}

func buildStateResponse(se websocket.StateElement) *rpc.ListenResponse {
	var stateResponse rpc.ListenResponse_State
	switch se.State {
	case websocket.Loading:
		stateResponse = rpc.ListenResponse_STATE_LOADING
	case websocket.Reconnecting:
		stateResponse = rpc.ListenResponse_STATE_RECONNECTING
	case websocket.Ready:
		stateResponse = rpc.ListenResponse_STATE_READY
	case websocket.Done:
		stateResponse = rpc.ListenResponse_STATE_DONE
	}
	return &rpc.ListenResponse{
		Content: &rpc.ListenResponse_State_{
			State: stateResponse,
		},
	}
}

func buildStripeEventResp(raw *proxy.StripeEvent) (*rpc.ListenResponse, error) {
	eventData, err := structpb.NewStruct(raw.Data)
	if err != nil {
		return nil, err
	}

	reqData, err := proxy.ExtractRequestData(raw.RequestData)

	if err != nil {
		return nil, err
	}

	request := rpc.StripeEvent_Request{
		Id:             reqData.ID,
		IdempotencyKey: reqData.IdempotencyKey,
	}

	return &rpc.ListenResponse{
		Content: &rpc.ListenResponse_StripeEvent{
			StripeEvent: &rpc.StripeEvent{
				Account:         raw.Account,
				ApiVersion:      raw.APIVersion,
				Created:         int64(raw.Created),
				Data:            eventData,
				Id:              raw.ID,
				Type:            raw.Type,
				Livemode:        raw.Livemode,
				PendingWebhooks: int64(raw.PendingWebhooks),
				Request:         &request,
			},
		},
	}, nil
}

func buildStripeV2EventResp(raw *proxy.V2EventPayload) (*rpc.ListenResponse, error) {
	relatedObject := rpc.V2StripeEvent_RelatedObject{
		Id:   raw.RelatedObject.ID,
		Type: raw.RelatedObject.Type,
		Url:  raw.RelatedObject.URL,
	}

	return &rpc.ListenResponse{
		Content: &rpc.ListenResponse_V2StripeEvent{
			V2StripeEvent: &rpc.V2StripeEvent{
				Created:       raw.Created,
				Data:          raw.Data,
				Id:            raw.ID,
				Object:        raw.Object,
				RelatedObject: &relatedObject,
				Type:          raw.Type,
				Context:       raw.Context,
			},
		},
	}, nil
}

func getRPCMethodFromRequestMethod(raw string) rpc.ListenResponse_EndpointResponse_Data_HttpMethod {
	var httpMethodResponse rpc.ListenResponse_EndpointResponse_Data_HttpMethod
	httpMethodResponse, ok := httpMethodMap[raw]
	if !ok {
		httpMethodResponse = rpc.ListenResponse_EndpointResponse_Data_HTTP_METHOD_UNSPECIFIED
	}
	return httpMethodResponse
}

func getFeatures(req *rpc.ListenRequest) []string {
	features := []string{}

	if len(req.Events) > 0 {
		features = append(features, webhooksWebSocketFeature)
	}

	if len(req.ThinEvents) > 0 {
		features = append(features, destinationsWebSocketFeature)
	}

	return features
}
