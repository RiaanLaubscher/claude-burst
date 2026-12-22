package metrics

import (
	"os"
	"slices"
	"strings"
	"time"
)

func TrafficPath(path string) string {
	return strings.TrimSuffix(path, ".jsonl") + ".traffic.jsonl"
}

type eventCursor struct {
	views []heldView
	i     int
	event Event
	ok    bool
}

func openCursor(files []string) (*eventCursor, error) {
	c := &eventCursor{i: -1}
	for _, f := range files {
		v, err := heldEvents(f)
		if err != nil {
			return nil, err
		}
		c.views = append(c.views, v)
	}
	c.next()
	return c, nil
}

func (c *eventCursor) next() {
	c.i++
	for len(c.views) > 0 && c.i >= c.views[0].len() {
		c.views, c.i = c.views[1:], 0
	}
	c.ok = len(c.views) > 0
	if c.ok {
		c.event = c.views[0].at(c.i)
	}
}

func scanWithTraffic(path string, start time.Time, fn func(Event)) (files int, err error) {
	modelFiles := historyFiles(path, start)
	trafficFiles := slices.DeleteFunc(historyFiles(TrafficPath(path), start), func(f string) bool {
		_, err := os.Stat(f)
		return err != nil
	})
	files = len(modelFiles) + len(trafficFiles)
	model, err := openCursor(modelFiles)
	if err != nil {
		return files, err
	}
	traffic, err := openCursor(trafficFiles)
	if err != nil {
		return files, err
	}
	for model.ok || traffic.ok {
		earlier := model
		if !model.ok || traffic.ok && traffic.event.Time.Before(model.event.Time) {
			earlier = traffic
		}
		fn(earlier.event)
		earlier.next()
	}
	return files, nil
}

func newest(path string, limit int) ([]Event, error) {
	v, err := heldEvents(path)
	if err != nil {
		return nil, err
	}
	n := v.len()
	out := make([]Event, 0, min(n, limit))
	for i := n - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, v.at(i))
	}
	return out, nil
}
