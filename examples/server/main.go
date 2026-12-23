package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	taskv1 "github.com/flightzw/protoc-gen-go-mcp/examples/api/task/v1"
	mcpruntime "github.com/flightzw/protoc-gen-go-mcp/runtime"
)

type taskService struct {
	mu    sync.RWMutex
	seq   int
	tasks map[string]*taskv1.Task
}

func newTaskService() *taskService {
	return &taskService{
		tasks: map[string]*taskv1.Task{
			"task-1": {
				Id:       "task-1",
				Title:    "Review protoc-gen-go-mcp design",
				Priority: taskv1.TaskPriority_TASK_PRIORITY_HIGH,
			},
		},
	}
}

func (s *taskService) GetTask(_ context.Context, req *taskv1.GetTaskRequest) (*taskv1.GetTaskResponse, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	task, ok := s.tasks[req.GetId()]
	if !ok {
		return nil, fmt.Errorf("task %q not found", req.GetId())
	}
	return &taskv1.GetTaskResponse{Task: task}, nil
}

func (s *taskService) CreateTask(_ context.Context, req *taskv1.CreateTaskRequest) (*taskv1.CreateTaskResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.seq++
	id := fmt.Sprintf("task-%d", s.seq+1)
	priority := req.GetPriority()
	if priority == taskv1.TaskPriority_TASK_PRIORITY_UNSPECIFIED {
		priority = taskv1.TaskPriority_TASK_PRIORITY_NORMAL
	}
	task := &taskv1.Task{
		Id:       id,
		Title:    req.GetTitle(),
		Priority: priority,
		DueAt:    req.GetDueAt(),
	}
	s.tasks[id] = task
	return &taskv1.CreateTaskResponse{Task: task}, nil
}

func (s *taskService) DeleteTask(_ context.Context, req *taskv1.DeleteTaskRequest) (*taskv1.DeleteTaskResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.tasks[req.GetId()]; !ok {
		return nil, fmt.Errorf("task %q not found", req.GetId())
	}
	delete(s.tasks, req.GetId())
	return &taskv1.DeleteTaskResponse{}, nil
}

func loggingMiddleware() mcpruntime.Middleware {
	return func(next mcpruntime.Handler) mcpruntime.Handler {
		return func(ctx context.Context, req any) (any, error) {
			if meta, ok := mcpruntime.ToolMetaFromContext(ctx); ok {
				log.Printf("mcp call tool=%s op=%s http=%s %s read_only=%v",
					meta.Name, meta.Operation, meta.HTTPMethod, meta.HTTPPath, meta.ReadOnly)
			}
			return next(ctx, req)
		}
	}
}

func main() {
	addr := flag.String("addr", ":8080", "HTTP listen address")
	readOnly := flag.Bool("readonly", false, "only register read-only MCP tools")
	flag.Parse()

	for _, meta := range taskv1.TaskServiceMCPTools() {
		log.Printf("discovered tool=%s op=%s read_only=%v", meta.Name, meta.Operation, meta.ReadOnly)
	}

	opts := []mcpruntime.RegisterOption{
		mcpruntime.WithMiddleware(loggingMiddleware()),
	}
	if *readOnly {
		opts = append(opts, mcpruntime.WithToolFilter(func(meta mcpruntime.ToolMeta) bool {
			return meta.ReadOnly
		}))
	}

	mcpSrv := mcp.NewServer(&mcp.Implementation{
		Name:    "task-mcp-example",
		Version: "v0.1.0",
	}, nil)
	taskv1.RegisterTaskServiceMCPServer(mcpSrv, newTaskService(), opts...)

	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return mcpSrv
	}, &mcp.StreamableHTTPOptions{
		Stateless: true,
	})

	log.Printf("listening on %s/mcp (readonly=%v)", *addr, *readOnly)
	if err := http.ListenAndServe(*addr, handler); err != nil {
		log.Fatal(err)
	}
}
