(function() {
    if (window.__waObserverInjected) return 'already_injected';

    window.__waMessageQueue = [];
    window.__waObserverInjected = true;

    function extractMessageInfo(node) {
        if (!node || !node.querySelector) return null;

        // Find the message container
        var container = node.matches && node.matches('[data-testid="msg-container"]')
            ? node
            : node.querySelector ? node.querySelector('[data-testid="msg-container"]') : null;
        if (!container) {
            // Fallback: look for message-in (incoming messages)
            container = node.matches && node.matches('.message-in')
                ? node
                : node.querySelector ? node.querySelector('.message-in') : null;
        }
        if (!container) return null;

        // Only process incoming messages (not sent by us)
        var isIncoming = container.classList.contains('message-in') ||
                         container.closest && container.closest('.message-in');
        // Also check via data-testid
        if (!isIncoming) {
            var row = container.closest ? container.closest('[data-testid="conv-msg-true"]') : null;
            if (row) isIncoming = false; // msg-true = sent by us
            var rowIn = container.closest ? container.closest('[data-testid="conv-msg-false"]') : null;
            if (rowIn) isIncoming = true;
        }

        // Extract text
        var textEl = container.querySelector('span.selectable-text');
        var text = '';
        if (textEl) {
            // Get innerText to handle formatted messages
            text = textEl.innerText || textEl.textContent || '';
        }
        if (!text) return null; // Skip non-text messages for now

        // Extract time
        var timeEl = container.querySelector('[data-testid="msg-meta"] span');
        if (!timeEl) {
            // Fallback: any small time element
            var allSpans = container.querySelectorAll('span');
            for (var i = 0; i < allSpans.length; i++) {
                var t = allSpans[i].textContent.trim();
                if (/^\d{1,2}:\d{2}$/.test(t)) {
                    timeEl = allSpans[i];
                    break;
                }
            }
        }
        var timeStr = timeEl ? timeEl.textContent.trim() : '';

        // Extract sender (for group chats)
        var senderEl = container.querySelector('[data-testid="msg-meta"] span[dir]');
        if (!senderEl) {
            senderEl = container.querySelector('span[data-testid="author"]');
        }
        var sender = senderEl ? senderEl.textContent.trim() : '';

        // Detect if group chat - check header for group name
        var isGroup = false;
        var header = document.querySelector('header [data-testid="conversation-info-header-chat-title"]');
        if (!header) header = document.querySelector('header span[data-testid="conversation-title"]');
        var chatName = header ? header.textContent.trim() : '';

        // If sender is different from chat name, it's likely a group
        if (sender && chatName && sender !== chatName) {
            isGroup = true;
        }

        // If no sender found, use the chat name from header
        if (!sender) {
            sender = chatName;
        }

        return {
            from: sender,
            text: text,
            time: timeStr,
            isGroup: isGroup
        };
    }

    // Find the message list container
    function findMessageList() {
        // Try multiple selectors
        var list = document.querySelector('[data-testid="conversation-panel-messages"]');
        if (!list) list = document.querySelector('[role="application"]');
        if (!list) list = document.querySelector('div.copyable-area div[tabindex="-1"]');
        return list;
    }

    function startObserver() {
        var msgList = findMessageList();
        if (!msgList) {
            // Retry after a delay
            setTimeout(startObserver, 2000);
            return;
        }

        var observer = new MutationObserver(function(mutations) {
            for (var i = 0; i < mutations.length; i++) {
                var mutation = mutations[i];
                if (mutation.type !== 'childList') continue;
                for (var j = 0; j < mutation.addedNodes.length; j++) {
                    var node = mutation.addedNodes[j];
                    if (node.nodeType !== 1) continue; // Element nodes only

                    var info = extractMessageInfo(node);
                    if (info && info.text) {
                        window.__waMessageQueue.push(info);
                        console.log('__WAMSG__' + JSON.stringify(info));
                    }
                }
            }
        });

        observer.observe(msgList, { childList: true, subtree: true });
        window.__waObserver = observer;
    }

    startObserver();

    // Also observe for conversation switches (re-attach observer)
    var panelObserver = new MutationObserver(function() {
        var msgList = findMessageList();
        if (msgList && !msgList.__waObserved) {
            msgList.__waObserved = true;
            startObserver();
        }
    });

    var main = document.querySelector('#main') || document.querySelector('[data-testid="conversation-panel-body"]');
    if (main) {
        panelObserver.observe(main, { childList: true, subtree: false });
    }

    return 'observer_injected';
})();
