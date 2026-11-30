package esphome

import (
	"testing"

	"github.com/mycontroller-org/esphome_api/pkg/api"
)

func TestClient_EntityListAcrossReconnectIsRaceFree(t *testing.T) {
	device := newFakeDevice(t)
	client, first := startSubscribedClient(t, device)

	for i := range 50 {
		if err := first.api.Write(&api.ListEntitiesBinarySensorResponse{Key: uint32(i), Name: "b"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := first.conn.Close(); err != nil {
		t.Fatal(err)
	}

	second := device.next(t)
	second.waitFor(t, &api.SubscribeVoiceAssistantRequest{})
	for i := range 50 {
		if err := second.api.Write(&api.ListEntitiesBinarySensorResponse{Key: uint32(i), Name: "b"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := second.api.Write(&api.ListEntitiesMediaPlayerResponse{Key: 77, Name: "speaker"}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "second entity list handled", func() bool { return client.MediaPlayerKey() == 77 })
}
