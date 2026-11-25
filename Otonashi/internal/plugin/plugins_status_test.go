package plugin

import (
	"context"
	"io"
	"log/slog"
	"reflect"
	"testing"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// 只读插件视图必须只包含"已启动且仍在运行"的代次：注册前为空，启动后
// 按 ID 排序，卸载后消失，管理器停止后归零。
func TestRunningPluginIDsTracksLifecycle(t *testing.T) {
	manager := NewWithOptions(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{})
	for _, id := range []string{"test.beta", "test.alpha"} {
		if err := manager.Register(&fakePlugin{descriptor: sdk.Descriptor{ID: id, Version: "1"}}); err != nil {
			t.Fatal(err)
		}
	}
	if ids := manager.RunningPluginIDs(); len(ids) != 0 {
		t.Fatalf("registered but not started plugins = %v", ids)
	}
	if manager.RunningPluginCount() != 0 {
		t.Fatal("count disagrees with an empty id list")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := manager.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if ids := manager.RunningPluginIDs(); !reflect.DeepEqual(ids, []string{"test.alpha", "test.beta"}) {
		t.Fatalf("running ids = %v", ids)
	}
	if manager.RunningPluginCount() != 2 {
		t.Fatal("count disagrees with the running id list")
	}

	// 返回的是副本：调用方修改不能影响管理器内部状态。
	ids := manager.RunningPluginIDs()
	ids[0] = "mutated"
	if manager.RunningPluginIDs()[0] != "test.alpha" {
		t.Fatal("RunningPluginIDs returned a shared slice")
	}

	if err := manager.Unload(context.Background(), "test.alpha"); err != nil {
		t.Fatal(err)
	}
	if got := manager.RunningPluginIDs(); !reflect.DeepEqual(got, []string{"test.beta"}) {
		t.Fatalf("after unload = %v", got)
	}

	if err := manager.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := manager.RunningPluginIDs(); len(got) != 0 {
		t.Fatalf("after stop = %v", got)
	}
}
