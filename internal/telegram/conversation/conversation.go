// Package conversation manages per-user conversation context for the bot.
package conversation

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
)

var (
	ErrConversationTimeout  = fmt.Errorf("conversation timed out")
	ErrConversationAborted  = fmt.Errorf("conversation aborted by user")
	ErrConversationCanceled = fmt.Errorf("conversation canceled")
)

const (
	conversationHandlerGroup = -100
	maxPendingReplies        = 16
	maxPendingCallbacks      = 64
	callbackAnswerTimeout    = 3 * time.Second
)

var nextWaitHandlerID atomic.Uint64

type conversationKey struct {
	chatID int64
	userID int64
}

type Manager struct {
	b                   *gotgbot.Bot
	d                   *ext.Dispatcher
	shutdown            context.Context
	activeConversations map[conversationKey]*Conversation
	mu                  sync.Mutex
}

func NewManager(shutdown context.Context, b *gotgbot.Bot, dispatcher *ext.Dispatcher) *Manager {
	return &Manager{
		b:                   b,
		d:                   dispatcher,
		shutdown:            shutdown,
		activeConversations: make(map[conversationKey]*Conversation),
	}
}

type Conversation struct {
	key           conversationKey
	timeout       time.Duration
	abortKeywords []string
	ctx           context.Context
	cancel        context.CancelFunc
	lastMessageID atomic.Int64
	manager       *Manager
	wait          *conversationWait
}

type ConversationOptions struct {
	Timeout       time.Duration
	AbortKeywords []string
}

func (m *Manager) Start(chatID, userID int64, opts ...*ConversationOptions) *Conversation {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := conversationKey{chatID: chatID, userID: userID}
	if existingConv := m.activeConversations[key]; existingConv != nil {
		existingConv.stopLocked()
	}

	options := ConversationOptions{Timeout: 60 * time.Second}
	if len(opts) > 0 && opts[0] != nil {
		if opts[0].Timeout > 0 {
			options.Timeout = opts[0].Timeout
		}
		options.AbortKeywords = slices.Clone(opts[0].AbortKeywords)
	}

	ctx, cancel := context.WithCancel(m.shutdown)
	conv := &Conversation{
		key:           key,
		timeout:       options.Timeout,
		abortKeywords: options.AbortKeywords,
		ctx:           ctx,
		cancel:        cancel,
		manager:       m,
	}

	if ctx.Err() == nil {
		m.activeConversations[key] = conv
	}
	return conv
}

func (c *Conversation) Cancel() {
	c.manager.mu.Lock()
	defer c.manager.mu.Unlock()
	c.stopLocked()
}

func (c *Conversation) stopLocked() {
	c.cancel()
	c.removeWaitLocked(c.wait)
	if c.manager.activeConversations[c.key] == c {
		delete(c.manager.activeConversations, c.key)
	}
}

func (c *Conversation) End() {
	c.Cancel()
}

func (c *Conversation) checkAbort(msg *gotgbot.Message) bool {
	if msg == nil || len(c.abortKeywords) == 0 {
		return false
	}
	text := strings.TrimSpace(msg.GetText())
	if text == "" {
		text = strings.TrimSpace(msg.Caption)
	}
	return slices.ContainsFunc(c.abortKeywords, func(keyword string) bool {
		return strings.EqualFold(text, keyword)
	})
}

func (c *Conversation) Context() context.Context {
	return c.ctx
}

type Response struct {
	Message  *gotgbot.Message
	Callback *gotgbot.CallbackQuery
}

func (c *Conversation) AwaitMessageOrCallback(ctx context.Context, promptID int64, callbackData string) (Response, error) {
	if promptID <= 0 || callbackData == "" {
		return Response{}, fmt.Errorf("prompt ID and callback data are required")
	}
	wait, err := c.registerWait(ctx, promptID, callbackData)
	if err != nil {
		return Response{}, err
	}
	defer c.removeWait(wait)
	return c.await(wait)
}

func (c *Conversation) await(wait *conversationWait) (Response, error) {
	timer := time.NewTimer(c.timeout)
	defer timer.Stop()

	var response Response
	var err error
	select {
	case response = <-wait.response:
	case <-c.ctx.Done():
	case <-wait.ctx.Done():
	case <-timer.C:
		err = ErrConversationTimeout
	}
	if canceled := c.waitError(wait.ctx); canceled != nil {
		return Response{}, canceled
	}
	if c.checkAbort(response.Message) {
		c.Cancel()
		return Response{}, ErrConversationAborted
	}
	return response, err
}

func (c *Conversation) waitError(ctx context.Context) error {
	if c.ctx.Err() != nil {
		return ErrConversationCanceled
	}
	return ctx.Err()
}

func (c *Conversation) registerWait(ctx context.Context, promptID int64, callbackData string) (*conversationWait, error) {
	m := c.manager
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := c.waitError(ctx); err != nil {
		return nil, err
	}
	if m.d == nil {
		return nil, fmt.Errorf("dispatcher is required for conversations")
	}
	if c.wait != nil {
		return nil, fmt.Errorf("conversation already waiting for a response")
	}

	wait := &conversationWait{
		name:         fmt.Sprintf("conversation_wait_%d", nextWaitHandlerID.Add(1)),
		conversation: c,
		ctx:          ctx,
		promptID:     promptID,
		callbackData: callbackData,
		response:     make(chan Response, 1),
	}
	c.wait = wait
	m.d.AddHandlerToGroup(wait, conversationHandlerGroup)
	return wait, nil
}

func (c *Conversation) removeWaitLocked(wait *conversationWait) {
	if wait != nil && c.wait == wait {
		c.manager.d.RemoveHandlerFromGroup(wait.name, conversationHandlerGroup)
		c.wait = nil
	}
}

func (c *Conversation) removeWait(wait *conversationWait) {
	c.manager.mu.Lock()
	defer c.manager.mu.Unlock()
	c.removeWaitLocked(wait)
}

func (c *Conversation) sendMessage(ctx context.Context, text string, opts *gotgbot.SendMessageOpts) (*gotgbot.Message, error) {
	if err := c.waitError(ctx); err != nil {
		return nil, err
	}

	requestCtx, cancel := context.WithCancel(c.ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	msg, err := c.manager.b.SendMessageWithContext(requestCtx, c.key.chatID, text, opts)
	if err != nil {
		msg = nil
	} else if msg != nil {
		c.lastMessageID.Store(msg.MessageId)
	}
	if canceled := c.waitError(ctx); canceled != nil {
		return msg, canceled
	}
	return msg, err
}

func (c *Conversation) GetLastMessageID() int64 {
	return c.lastMessageID.Load()
}

func (c *Conversation) Ask(ctx context.Context, text string, opts *gotgbot.SendMessageOpts) (*gotgbot.Message, error) {
	_, response, err := c.ask(ctx, text, opts, "")
	return response.Message, err
}

func (c *Conversation) AskMessageOrCallback(ctx context.Context, text string, opts *gotgbot.SendMessageOpts, callbackData string) (*gotgbot.Message, Response, error) {
	if callbackData == "" {
		return nil, Response{}, fmt.Errorf("callback data is required")
	}
	return c.ask(ctx, text, opts, callbackData)
}

func (c *Conversation) ask(ctx context.Context, text string, opts *gotgbot.SendMessageOpts, callbackData string) (*gotgbot.Message, Response, error) {
	wait, err := c.registerWait(ctx, 0, callbackData)
	if err != nil {
		return nil, Response{}, err
	}
	defer c.removeWait(wait)

	prompt, err := c.sendMessage(ctx, text, opts)
	if prompt != nil && prompt.MessageId > 0 {
		wait.bindPrompt(prompt.MessageId)
	}
	if err != nil {
		return nil, Response{}, fmt.Errorf("sending message: %w", err)
	}
	if prompt == nil || prompt.MessageId <= 0 {
		return nil, Response{}, fmt.Errorf("sent message has no prompt ID")
	}

	response, err := c.await(wait)
	return prompt, response, err
}

type conversationWait struct {
	name             string
	conversation     *Conversation
	ctx              context.Context
	promptID         int64
	callbackData     string
	response         chan Response
	pending          []promptReply
	pendingCallbacks []promptReply
	answered         map[string]struct{}
	delivered        bool
}

type promptReply struct {
	promptID int64
	response Response
}

func (w *conversationWait) candidate(ctx *ext.Context) promptReply {
	key := w.conversation.key
	if msg := ctx.Message; msg != nil && msg.Chat.Id == key.chatID && msg.From != nil && msg.From.Id == key.userID {
		if msg.From.IsBot || msg.ReplyToMessage == nil || msg.ReplyToMessage.MessageId <= 0 {
			return promptReply{}
		}
		if len(msg.Entities) > 0 && msg.Entities[0].Type == "bot_command" && msg.Entities[0].Offset == 0 {
			return promptReply{}
		}
		return promptReply{msg.ReplyToMessage.MessageId, Response{Message: msg}}
	}

	if cb := ctx.CallbackQuery; w.callbackData != "" && cb != nil && cb.Id != "" && !cb.From.IsBot && cb.Data == w.callbackData && cb.From.Id == key.userID &&
		cb.Message != nil && cb.Message.GetChat().Id == key.chatID && cb.Message.GetMessageId() > 0 {
		return promptReply{cb.Message.GetMessageId(), Response{Callback: cb}}
	}
	return promptReply{}
}

func (w *conversationWait) CheckUpdate(_ *gotgbot.Bot, ctx *ext.Context) bool {
	return w.candidate(ctx).promptID != 0
}

func (w *conversationWait) bindPrompt(promptID int64) {
	c := w.conversation
	c.manager.mu.Lock()
	w.promptID = promptID
	var response Response
	for _, candidate := range w.pending {
		if candidate.promptID == promptID {
			response = candidate.response
			break
		}
	}
	var answers []string
	if callbackID := w.claimCallbackLocked(response.Callback); callbackID != "" {
		answers = append(answers, callbackID)
	}
	for _, candidate := range w.pendingCallbacks {
		if candidate.promptID != promptID {
			continue
		}
		if response == (Response{}) {
			response = candidate.response
		}
		if callbackID := w.claimCallbackLocked(candidate.response.Callback); callbackID != "" {
			answers = append(answers, callbackID)
		}
	}
	if response != (Response{}) && w.canAcceptLocked() {
		w.deliverLocked(response)
	}
	w.pending = nil
	w.pendingCallbacks = nil
	c.manager.mu.Unlock()
	w.answerCallbacks(c.manager.b, answers...)
}

func (w *conversationWait) HandleUpdate(b *gotgbot.Bot, ctx *ext.Context) error {
	candidate := w.candidate(ctx)
	c := w.conversation
	c.manager.mu.Lock()
	if candidate.promptID == 0 || c.wait != w {
		c.manager.mu.Unlock()
		return ext.ContinueGroups
	}
	if w.promptID == 0 {
		if w.canAcceptLocked() {
			w.bufferLocked(candidate)
		}
		c.manager.mu.Unlock()
		return ext.ContinueGroups
	}
	if candidate.promptID != w.promptID {
		c.manager.mu.Unlock()
		return ext.ContinueGroups
	}
	deliver := w.canAcceptLocked()
	if deliver {
		w.deliverLocked(candidate.response)
	}
	callbackID := w.claimCallbackLocked(candidate.response.Callback)
	c.manager.mu.Unlock()
	if callbackID != "" {
		w.answerCallbacks(b, callbackID)
	} else if !deliver {
		return ext.ContinueGroups
	}
	return nil
}

func (w *conversationWait) canAcceptLocked() bool {
	c := w.conversation
	return c.wait == w && !w.delivered && c.waitError(w.ctx) == nil
}

func (w *conversationWait) bufferLocked(candidate promptReply) {
	if cb := candidate.response.Callback; cb != nil {
		alreadyBuffered := slices.ContainsFunc(w.pendingCallbacks, func(reply promptReply) bool {
			return reply.promptID == candidate.promptID && reply.response.Callback.Id == cb.Id
		})
		if !alreadyBuffered {
			if len(w.pendingCallbacks) == maxPendingCallbacks {
				copy(w.pendingCallbacks, w.pendingCallbacks[1:])
				w.pendingCallbacks = w.pendingCallbacks[:maxPendingCallbacks-1]
			}
			w.pendingCallbacks = append(w.pendingCallbacks, candidate)
		}
	}
	for _, reply := range w.pending {
		if reply.promptID == candidate.promptID {
			return
		}
	}
	if len(w.pending) == maxPendingReplies {
		copy(w.pending, w.pending[1:])
		w.pending = w.pending[:maxPendingReplies-1]
	}
	w.pending = append(w.pending, candidate)
}

func (w *conversationWait) deliverLocked(response Response) {
	w.delivered = true
	w.response <- response
}

func (w *conversationWait) claimCallbackLocked(callback *gotgbot.CallbackQuery) string {
	if callback == nil {
		return ""
	}
	if _, exists := w.answered[callback.Id]; exists {
		return ""
	}
	if w.answered == nil {
		w.answered = make(map[string]struct{})
	}
	w.answered[callback.Id] = struct{}{}
	return callback.Id
}

func (w *conversationWait) answerCallbacks(b *gotgbot.Bot, callbackIDs ...string) {
	if len(callbackIDs) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(w.ctx), callbackAnswerTimeout)
	defer cancel()
	if len(callbackIDs) == 1 {
		_, _ = b.AnswerCallbackQueryWithContext(ctx, callbackIDs[0], nil)
		return
	}
	var answers sync.WaitGroup
	for _, callbackID := range callbackIDs {
		answers.Go(func() { _, _ = b.AnswerCallbackQueryWithContext(ctx, callbackID, nil) })
	}
	answers.Wait()
}

func (w *conversationWait) Name() string {
	return w.name
}
