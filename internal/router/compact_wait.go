package router

import (
	"context"
	"io"
	"net/http"
	"sync"
)

type turnAnswer struct {
	once    sync.Once
	started chan struct{}
}

func (a *turnAnswer) start() { a.once.Do(func() { close(a.started) }) }

type turnAnswerKey struct{}

func withTurnAnswer(in *http.Request) (*http.Request, func()) {
	a := &turnAnswer{started: make(chan struct{})}
	return in.WithContext(context.WithValue(in.Context(), turnAnswerKey{}, a)), a.start
}

func awaitTurnAnswer(ctx, turn context.Context) {
	a, ok := turn.Value(turnAnswerKey{}).(*turnAnswer)
	if !ok {
		return
	}
	select {
	case <-a.started:
	case <-ctx.Done():
	}
}

func noteTurnAnswer(turn context.Context, body io.ReadCloser) io.ReadCloser {
	a, ok := turn.Value(turnAnswerKey{}).(*turnAnswer)
	if !ok {
		return body
	}
	return &answerBody{ReadCloser: body, answer: a}
}

type answerBody struct {
	io.ReadCloser
	answer *turnAnswer
}

func (b *answerBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.answer.start()
	}
	return n, err
}
