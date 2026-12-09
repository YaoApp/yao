//go:build e2e

package computer_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	taocomputer "github.com/yaoapp/yao/modules/tao/computer"
)

func TestE2ECloudTaskModelStore(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	store := taocomputer.CloudTaskModelStore()
	task := &taocomputer.CloudTask{
		ID: "task_e2e_" + time.Now().Format("150405000000000"), Status: taocomputer.TaskStatusQueued,
		Phase: taocomputer.TaskPhasePurchase, DedupeKey: "dedupe-e2e-" + time.Now().Format("150405000000000"),
		UserID: "user-e2e", BillingUserID: "user-e2e", TaoName: "host", Resource: "flex-2c2g",
		Region: "bj-cn", Image: "tao-base-1.0", BillingUnit: "HOUR", ComputerName: "cloud",
		Visibility: "private", RequestParams: map[string]any{"image": "tao-base-1.0", "disk_gb": float64(50)},
		CreatedAt: time.Now().UTC(),
	}
	if err := store.Create(ctx, task); err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Cleanup(func() { _ = store.Delete(context.Background(), task.ID) })
	got, err := store.Get(ctx, task.ID)
	if err != nil || got.TaoName != "host" || got.RequestParams["image"] != "tao-base-1.0" {
		t.Fatalf("get=%+v err=%v", got, err)
	}
	if _, err := store.GetByDedupe(ctx, task.DedupeKey); err != nil {
		t.Fatalf("dedupe lookup: %v", err)
	}
	if _, err := store.GetByDedupe(ctx, "missing"); !errors.Is(err, taocomputer.ErrTaskNotFound) {
		t.Fatalf("missing dedupe err=%v", err)
	}
	runnable, err := store.ListRunnable(ctx, 100)
	if err != nil {
		t.Fatalf("list runnable: %v", err)
	}
	found := false
	for _, item := range runnable {
		if item.ID == task.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("task not in runnable: %+v", runnable)
	}
	task.Status = taocomputer.TaskStatusRunning
	started := time.Now().UTC()
	task.StartedAt = &started
	task.Attempts = 1
	if err := store.Update(ctx, task); err != nil {
		t.Fatalf("update: %v", err)
	}
	if err := store.ResetRunning(ctx); err != nil {
		t.Fatalf("reset: %v", err)
	}
	got, err = store.Get(ctx, task.ID)
	if err != nil || got.Status != taocomputer.TaskStatusQueued || got.StartedAt != nil {
		t.Fatalf("reset task=%+v err=%v", got, err)
	}
	if view := got.View(); view.TaskID != task.ID || view.Status != taocomputer.TaskStatusQueued {
		t.Fatalf("view=%+v", view)
	}
}

func TestE2ECloudTaskModelStoreErrorBranches(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	store := taocomputer.CloudTaskModelStore()
	if _, err := store.Get(ctx, "task-missing"); !errors.Is(err, taocomputer.ErrTaskNotFound) {
		t.Fatalf("missing get err=%v", err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	task := &taocomputer.CloudTask{ID: "task_canceled", Status: taocomputer.TaskStatusQueued, Phase: taocomputer.TaskPhasePurchase, DedupeKey: "dedupe-canceled"}
	for name, fn := range map[string]func() error{
		"create":       func() error { return store.Create(canceled, task) },
		"get":          func() error { _, err := store.Get(canceled, "task-missing"); return err },
		"getByDedupe":  func() error { _, err := store.GetByDedupe(canceled, "missing"); return err },
		"update":       func() error { return store.Update(canceled, task) },
		"listRunnable": func() error { _, err := store.ListRunnable(canceled, 1); return err },
		"resetRunning": func() error { return store.ResetRunning(canceled) },
		"delete":       func() error { return store.Delete(canceled, "task-missing") },
	} {
		if err := fn(); !errors.Is(err, context.Canceled) {
			t.Fatalf("%s canceled err=%v", name, err)
		}
	}
}

func TestE2ECloudTaskModelStoreLimitAndDuplicate(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	store := taocomputer.CloudTaskModelStore()
	now := time.Now().Format("150405000000000")
	tasks := []*taocomputer.CloudTask{
		{ID: "task_limit_a_" + now, Status: taocomputer.TaskStatusQueued, Phase: taocomputer.TaskPhasePurchase, DedupeKey: "dedupe-limit-a-" + now, UserID: "u", TaoName: "a", Resource: "r", Region: "r", Image: "i", BillingUnit: "HOUR", ComputerName: "a", Visibility: "private", CreatedAt: time.Now().UTC()},
		{ID: "task_limit_b_" + now, Status: taocomputer.TaskStatusQueued, Phase: taocomputer.TaskPhasePurchase, DedupeKey: "dedupe-limit-b-" + now, UserID: "u", TaoName: "b", Resource: "r", Region: "r", Image: "i", BillingUnit: "HOUR", ComputerName: "b", Visibility: "private", CreatedAt: time.Now().UTC()},
	}
	for _, task := range tasks {
		if err := store.Create(ctx, task); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func(t *taocomputer.CloudTask) func() { return func() { _ = store.Delete(context.Background(), t.ID) } }(task))
	}
	limited, err := store.ListRunnable(ctx, 1)
	if err != nil || len(limited) != 1 {
		t.Fatalf("limit list=%+v err=%v", limited, err)
	}
	if all, err := store.ListRunnable(ctx, 0); err != nil || len(all) < 2 {
		t.Fatalf("unlimited list=%+v err=%v", all, err)
	}
	duplicate := *tasks[0]
	duplicate.ID = duplicate.ID + "_dup"
	if err := store.Create(ctx, &duplicate); err == nil {
		t.Fatal("duplicate dedupe key should fail")
	}
	if err := store.ResetRunning(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestE2ECloudTaskConcurrentUpdates(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	store := taocomputer.CloudTaskModelStore()
	now := time.Now().Format("150405000000000")
	task := &taocomputer.CloudTask{
		ID: "task_race_" + now, Status: taocomputer.TaskStatusQueued, Phase: taocomputer.TaskPhasePurchase,
		DedupeKey: "dedupe-race-" + now, UserID: "user-race", BillingUserID: "user-race",
		TaoName: "host", Resource: "flex-2c2g", Region: "bj-cn", Image: "tao-base-1.0",
		BillingUnit: "HOUR", ComputerName: "cloud", Visibility: "private", CreatedAt: time.Now().UTC(),
	}
	if err := store.Create(ctx, task); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Delete(context.Background(), task.ID) })
	const workers = 32
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			copy := *task
			copy.Attempts = i + 1
			copy.Phase = taocomputer.TaskPhaseProvision
			if err := store.Update(ctx, &copy); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent task update: %v", err)
	}
	got, err := store.Get(ctx, task.ID)
	if err != nil || got == nil {
		t.Fatalf("get task: %v", err)
	}
}

func TestE2ECancelForComputerWithConcurrentTaskUpdates(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	store := taocomputer.CloudTaskModelStore()
	active := store.(interface {
		UpdateActive(context.Context, *taocomputer.CloudTask) error
	})
	now := time.Now().Format("150405000000000")
	task := &taocomputer.CloudTask{
		ID: "task_cancel_race_" + now, Status: taocomputer.TaskStatusRunning, Phase: taocomputer.TaskPhaseTai,
		ComputerID: "cmp-cancel-race-" + now, DedupeKey: "dedupe-cancel-race-" + now,
		UserID: "user-cancel-race", BillingUserID: "user-cancel-race", TaoName: "host",
		Resource: "flex-2c2g", Region: "bj-cn", Image: "tao-base-1.0", BillingUnit: "HOUR",
		ComputerName: "cloud", Visibility: "private", CreatedAt: time.Now().UTC(),
	}
	if err := store.Create(ctx, task); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Delete(context.Background(), task.ID) })

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			copy := *task
			copy.Attempts++
			copy.Phase = taocomputer.TaskPhaseTai
			_ = active.UpdateActive(ctx, &copy)
		}
	}()

	svc := taocomputer.NewService(nil, nil).WithCloudTasks(store)
	canceled, err := svc.CancelForComputer(ctx, task.ComputerID, "disconnect")
	close(stop)
	wg.Wait()
	if err != nil || canceled != 1 {
		t.Fatalf("canceled=%d err=%v", canceled, err)
	}
	// A second cancel finalizes the row if the concurrent updater won the last
	// write before it observed the stop channel.
	if _, err := svc.CancelForComputer(ctx, task.ComputerID, "disconnect"); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(ctx, task.ID)
	if err != nil || got.Status != taocomputer.TaskStatusCanceled {
		t.Fatalf("task=%+v err=%v", got, err)
	}
}

func TestE2ECloudTaskUpdateActiveRejectsCanceled(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	store := taocomputer.CloudTaskModelStore()
	active := store.(interface {
		UpdateActive(context.Context, *taocomputer.CloudTask) error
	})
	now := time.Now().Format("150405000000000")
	task := &taocomputer.CloudTask{
		ID: "task_active_" + now, Status: taocomputer.TaskStatusRunning, Phase: taocomputer.TaskPhaseTai,
		DedupeKey: "dedupe-active-" + now, UserID: "user-active", BillingUserID: "user-active",
		TaoName: "host", Resource: "flex-2c2g", Region: "bj-cn", Image: "tao-base-1.0",
		BillingUnit: "HOUR", ComputerName: "cloud", Visibility: "private", CreatedAt: time.Now().UTC(),
	}
	if err := store.Create(ctx, task); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Delete(context.Background(), task.ID) })
	canceled := *task
	canceled.Status = taocomputer.TaskStatusCanceled
	if err := store.Update(ctx, &canceled); err != nil {
		t.Fatal(err)
	}
	if current, err := store.Get(ctx, task.ID); err != nil || current.Status != taocomputer.TaskStatusCanceled {
		t.Fatalf("after raw update=%+v err=%v", current, err)
	}
	running := *task
	running.Attempts++
	if err := active.UpdateActive(ctx, &running); !errors.Is(err, taocomputer.ErrTaskCanceled) {
		t.Fatalf("UpdateActive err=%v", err)
	}
	got, err := store.Get(ctx, task.ID)
	if err != nil || got.Status != taocomputer.TaskStatusCanceled {
		t.Fatalf("task=%+v err=%v", got, err)
	}
}

func TestE2ECloudTaskListByComputer(t *testing.T) {
	_ = testEnvironment(t)
	ctx := context.Background()
	store := taocomputer.CloudTaskModelStore()
	now := time.Now().Format("150405000000000")
	computerID := "cmp-list-" + now
	tasks := []*taocomputer.CloudTask{
		{ID: "task_list_a_" + now, Status: taocomputer.TaskStatusQueued, Phase: taocomputer.TaskPhasePurchase, DedupeKey: "dedupe-list-a-" + now, ComputerID: computerID, CreatedAt: time.Now().UTC()},
		{ID: "task_list_b_" + now, Status: taocomputer.TaskStatusFailed, Phase: taocomputer.TaskPhasePurchase, DedupeKey: "dedupe-list-b-" + now, ComputerID: computerID, CreatedAt: time.Now().UTC()},
		{ID: "task_list_c_" + now, Status: taocomputer.TaskStatusCanceled, Phase: taocomputer.TaskPhasePurchase, DedupeKey: "dedupe-list-c-" + now, ComputerID: "cmp-other-" + now, CreatedAt: time.Now().UTC()},
	}
	for _, task := range tasks {
		if err := store.Create(ctx, task); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func(id string) func() { return func() { _ = store.Delete(context.Background(), id) } }(task.ID))
	}
	got, err := store.ListByComputer(ctx, computerID)
	if err != nil || len(got) != 2 {
		t.Fatalf("list=%+v err=%v", got, err)
	}
	if empty, err := store.ListByComputer(ctx, ""); err != nil || len(empty) != 0 {
		t.Fatalf("empty list=%+v err=%v", empty, err)
	}
}
