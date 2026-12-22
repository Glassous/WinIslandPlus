package main

import "context"

type captionJob struct {
	captionAudio
	epoch uint64
}

// One capture producer and one recognizer. Keep at most one pending
// request. A partial update should never displace a completed sentence.
type captionQueue chan captionJob

func (q captionQueue) offer(job captionJob) {
	select {
	case pending := <-q:
		if pending.epoch == job.epoch && pending.final && !job.final {
			job = pending
		}
	default:
	}
	q <- job
}

type captionRecognition struct {
	Text     string `json:"text"`
	Language string `json:"language"`
}

type captionRecognizer func(context.Context, []byte, string) (captionRecognition, error)

func runCaptionRecognition(ctx context.Context, cfg config, stream *captionStream, running func() string, failure string, prepare func(context.Context) error, recognize captionRecognizer) error {
	ctx, cancel := context.WithCancel(ctx)
	queue := make(captionQueue, 1)
	// Capture immediately during model load. Only inference needs a ready server.
	var prepareErr error
	ready := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		if prepare != nil {
			prepareErr = prepare(ctx)
		}
		if prepareErr != nil {
			cancel()
			return
		}
		stream.status(running())
		close(ready)
		for {
			select {
			case <-ctx.Done():
				return
			case job := <-queue:
				reqCtx, finish, lang := stream.requestContext(ctx, job.epoch)
				if reqCtx == nil {
					continue
				}
				result, err := recognize(reqCtx, encodeWav16kMono(job.samples), lang)
				finish()
				if ctx.Err() != nil || stream.epoch.Load() != job.epoch {
					continue
				}
				if err != nil {
					stream.status(failure)
					continue
				}
				stream.status(running())
				if lang == "" {
					lang = result.Language
				}
				stream.emitLanguage(job.epoch, result.Text, job.final, lang)
			}
		}
	}()
	err := runWASAPILoopback(ctx, cfg, stream, queue.offer, func(status string) {
		if status == "运行中" {
			select {
			case <-ready:
				status = running()
			default:
				return
			}
		}
		stream.status(status)
	})
	cancel()
	<-done
	if prepareErr != nil {
		return prepareErr
	}
	return err
}
