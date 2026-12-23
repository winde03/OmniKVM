package platform

import (
	"testing"
	"time"
)

func TestSharedWindowChildFocus(t *testing.T) {
	now := time.Now()
	c := controlFocus{hit: 30}
	if !c.observe(20, false, false, now) || c.pinned != 0 || c.observe(20, false, true, now) {
		t.Fatal("asynchronous click armed the previously focused sibling")
	}
	if !c.observe(30, false, true, now) || c.pinned != 30 || !c.observe(30, false, true, now) {
		t.Fatal("typing in the clicked edit control failed")
	}
	if c.observe(31, false, true, now) || c.observe(31, true, false, now) || c.observe(0, false, true, now) {
		t.Fatal("unexpected focus transfer within the same window")
	}
	c.navigateUntil = now.Add(100 * time.Millisecond)
	if !c.observe(0, false, false, now) || !c.observe(32, false, true, now) || c.pinned != 32 || c.observe(33, false, true, now) {
		t.Fatal("explicit Tab must allow at most one transfer")
	}
	c.navigateUntil = now.Add(100 * time.Millisecond)
	if c.observe(33, false, true, now.Add(time.Second)) {
		t.Fatal("expired navigation allowed a focus transfer")
	}
	c = controlFocus{hit: 40}
	if !c.observe(41, true, true, now) || c.observe(42, true, true, now) {
		t.Fatal("compound control changed its pinned child")
	}
}

func TestRendererClickThenFirstCharacter(t *testing.T) {
	const root, renderer, other = uintptr(1), uintptr(2), uintptr(3)
	const class = "Chrome_RenderWidgetHostHWND"
	now := time.Now()
	for _, p := range [][2]uintptr{{root, renderer}, {renderer, root}} {
		c := controlFocus{hit: p[0], x: -3, y: 76}
		child := c.rendererChild(root, p[1])
		if child != renderer {
			t.Fatal("missing renderer child", p)
		}
		match := c.onRenderer(class, true, -400, 16, 10, 300)
		if !match || !c.observe(p[1], match, false, now) || !c.observe(p[1], false, true, now) || c.pinned != p[1] {
			t.Fatal("first character rejected", p)
		}
		if c.observe(other, false, true, now) || c.observe(0, false, true, now) {
			t.Fatal("lost focus accepted")
		}
	}
	c := controlFocus{hit: renderer, x: 100, y: 50}
	if c.rendererChild(root, other) != 0 || c.rendererChild(root, 0) != 0 || c.rendererChild(root, renderer) != 0 {
		t.Fatal("sibling, missing focus, or exact match took renderer exception")
	}
	if c.onRenderer("Edit", true, 0, 0, 400, 300) || c.onRenderer(class, false, 0, 0, 400, 300) || c.onRenderer(class, true, 0, 0, 100, 100) ||
		c.onRenderer(class, true, 0, 60, 400, 300) || c.observe(root, false, true, now) {
		t.Fatal("renderer authorization was too broad")
	}
}
