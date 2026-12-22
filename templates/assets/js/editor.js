(() => {
    const PREFIX_SYNC = "sync:";
    const PREFIX_PREVIEW = "preview:";
    const PREFIX_FORMATTED = "formatted:";
    const PREFIX_DRAFT = "draft:";
    const PREFIX_DRAFTS = "drafts:";
    const PREFIX_SAVED = "saved:";
    const PREFIX_SAVEFAILED = "savefailed:";
    const PREFIX_CLEARED = "cleared:";
    const PREFIX_DRAFTGEN = "draftgen:";
    const PREFIX_PLUGIN = "plugin:";
    const PREFIX_PLUGIN_RESULT = "pluginresult:";

    const editorStates = new WeakMap();

    const hashContent = (content) => {
        const bytes = new TextEncoder().encode(content);
        let hi = 0xcbf29ce4, lo = 0x84222325;
        for (const byte of bytes) {
            lo = (lo ^ byte) >>> 0;
            const loPart = lo * 0x1b3;
            const hiPart = hi * 0x1b3 + Math.floor(loPart / 0x100000000) + (lo & 0xffffff) * 256;
            lo = loPart >>> 0;
            hi = hiPart >>> 0;
        }
        return hi.toString(16).padStart(8, '0') + lo.toString(16).padStart(8, '0');
    };

    const updateDraftURL = (draftID) => {
        const url = new URL(window.location.href);
        if (url.searchParams.get('draft') !== draftID) {
            url.searchParams.set('draft', draftID);
            window.history.replaceState(null, '', url.toString());
        }
    };

    const updateDraftSelection = (draftID) => {
        const hiddenDraft = document.getElementById('editor-drafts-current');
        const publishDraft = document.getElementById('editor-drafts-publish');
        const select = document.getElementById('editor-drafts-select');
        const previousDraft = hiddenDraft ? hiddenDraft.value : '';
        if (hiddenDraft) hiddenDraft.value = draftID;
        if (publishDraft) publishDraft.value = draftID;
        if (select) {
            if (previousDraft && previousDraft !== draftID) {
                const previousOption = Array.from(select.options).find(option => option.value === previousDraft);
                if (previousOption) previousOption.remove();
            }
            const hasOption = Array.from(select.options).some(option => option.value === draftID);
            if (!hasOption) {
                const url = new URL(window.location.href);
                url.searchParams.set('draft', draftID);
                window.location.href = url.toString();
                return;
            }
            select.value = draftID;
        }
        updateDraftURL(draftID);
    };

    const updateDraftList = (drafts) => {
        const select = document.getElementById('editor-drafts-select');
        const hiddenDraft = document.getElementById('editor-drafts-current');
        if (!select || !hiddenDraft || !Array.isArray(drafts)) return;
        const currentDraft = hiddenDraft.value;
        while (select.firstChild) select.removeChild(select.firstChild);
        for (const draft of drafts) {
            if (!draft || typeof draft.id !== 'string') continue;
            const option = document.createElement('option');
            option.value = draft.id;
            option.textContent = draft.label || draft.id;
            select.appendChild(option);
        }
        if (Array.from(select.options).some(option => option.value === currentDraft)) {
            select.value = currentDraft;
        } else if (drafts.length > 0 && drafts[0] && typeof drafts[0].id === 'string') {
            updateDraftSelection(drafts[0].id);
        } else {
            window.location.reload();
        }
    };

    const execUndoableReplace = (element, newContent, cursorPos) => {
        element.focus();
        element.select();
        document.execCommand('insertText', false, newContent);
        element.selectionStart = element.selectionEnd = cursorPos;
    };

    const setupWS = (element) => {
        if (!element.dataset.ws) return;
        let wsPath = element.dataset.ws;
        const queryIndex = wsPath.indexOf('?');
        const wsParams = new URLSearchParams(queryIndex >= 0 ? wsPath.slice(queryIndex + 1) : '');
        const preview = wsParams.get('preview') === '1';
        const sync = wsParams.get('sync') === '1';
        let activeDraftID = wsParams.get('draft') || '';
        let activeGeneration = element.dataset.draftGeneration || '0';
        let handshakeComplete = false;

        const previewContainer = preview ? document.getElementById(element.dataset.preview) : null;
        if (preview && !previewContainer) return;

        let ws = null;
        let debounceTimeout;
        let retryTimeout = null;
        let retryDelay = 1000;
        let activeSave = null;
        let queuedAutoSave = false;
        let dirty = false;
        let applyingRemote = false;
        let fallbackDraftPending = false;
        let saveCounter = 0;
        let actionCounter = 0;
        let cachedHashContent = null;
        let cachedHash = '';
        const pendingActions = new Map();
        const actionContentHash = (content) => {
            if (content !== cachedHashContent) {
                cachedHashContent = content;
                cachedHash = hashContent(content);
            }
            return cachedHash;
        };
        const clearPendingSend = () => {
            if (debounceTimeout) {
                clearTimeout(debounceTimeout);
                debounceTimeout = null;
            }
        };
        const clearRetry = () => {
            if (retryTimeout) {
                clearTimeout(retryTimeout);
                retryTimeout = null;
            }
        };
        const updateActiveDraftID = (draftID) => {
            activeDraftID = draftID;
            const base = wsPath.split('?')[0];
            const params = new URLSearchParams(wsPath.includes('?') ? wsPath.slice(wsPath.indexOf('?') + 1) : '');
            if (draftID) params.set('draft', draftID);
            else params.delete('draft');
            wsPath = base + (params.toString() ? `?${params.toString()}` : '');
        };
        const scheduleRetry = () => {
            if (!sync || !dirty || retryTimeout) return;
            if (!ws || ws.readyState !== WebSocket.OPEN) return;
            const delay = retryDelay;
            retryDelay = Math.min(retryDelay * 2, 30000);
            retryTimeout = setTimeout(() => {
                retryTimeout = null;
                runAutosave();
            }, delay);
        };
        const finishActiveSave = (success, saveId) => {
            if (!activeSave) return;
            if (saveId !== undefined && activeSave.id !== saveId) return;
            const save = activeSave;
            activeSave = null;
            clearTimeout(save.timeout);
            if (success) {
                clearRetry();
                retryDelay = 1000;
                if (element.value === save.content) dirty = false;
            } else {
                dirty = true;
                scheduleRetry();
            }
            save.resolve(success);
            const shouldRunAutosave = queuedAutoSave;
            queuedAutoSave = false;
            if (success && shouldRunAutosave) {
                setTimeout(runAutosave, 0);
            }
        };
        const startSave = (content) => {
            let resolveSave;
            const promise = new Promise((resolve) => {
                resolveSave = resolve;
            });
            const id = String(++saveCounter);
            const timeout = setTimeout(() => finishActiveSave(false, id), 10000);
            activeSave = {id, content, timeout, resolve: resolveSave, promise};
            try {
                ws.send(new TextEncoder().encode(`${id}\n${activeDraftID}\n${activeGeneration}\n${content}`));
            } catch (error) {
                console.error('Failed to save draft:', error);
                finishActiveSave(false, id);
            }
            return promise;
        };
        const runAutosave = () => {
            if (!sync || !handshakeComplete || !dirty) return;
            if (!ws || ws.readyState !== WebSocket.OPEN) return;
            if (activeSave) {
                queuedAutoSave = true;
                return;
            }
            clearRetry();
            startSave(element.value);
        };
        const waitForOpen = (timeoutMs) => new Promise((resolve) => {
            const deadline = Date.now() + timeoutMs;
            const check = () => {
                if (ws && ws.readyState === WebSocket.OPEN && (!sync || handshakeComplete)) {
                    resolve(true);
                    return;
                }
                if (Date.now() >= deadline) {
                    resolve(false);
                    return;
                }
                setTimeout(check, 50);
            };
            check();
        });
        const saveDraft = async () => {
            clearPendingSend();
            clearRetry();
            queuedAutoSave = false;
            if (!sync) return false;
            while (true) {
                if (!ws || ws.readyState !== WebSocket.OPEN) {
                    if (!(await waitForOpen(5000))) return false;
                }
                if (activeSave) {
                    await activeSave.promise;
                    continue;
                }
                if (!dirty) return true;
                const content = element.value;
                if (!(await startSave(content))) return false;
                if (!dirty && element.value === content) return true;
            }
        };
        const rejectPendingActions = (error) => {
            for (const pending of pendingActions.values()) {
                clearTimeout(pending.timeout);
                pending.reject(error);
            }
            pendingActions.clear();
        };
        const runAction = async (request) => {
            const content = element.value;
            const contentHash = actionContentHash(content);
            const draftID = activeDraftID;
            const generation = activeGeneration;
            if (!request || typeof request.action !== 'string' || !request.action ||
                !Number.isInteger(request.start) || !Number.isInteger(request.end) ||
                request.start < 0 || request.end < request.start || request.end > content.length ||
                (request.data !== undefined && typeof request.data !== 'string')) {
                throw new Error('Invalid editor action');
            }
            if (!(await waitForOpen(5000)) || element.value !== content ||
                activeDraftID !== draftID || activeGeneration !== generation) {
                throw new Error('Editor content changed or WebSocket is unavailable');
            }
            if (sync) {
                if (!(await saveDraft())) throw new Error('Failed to sync editor content');
            } else if (preview && ws && ws.readyState === WebSocket.OPEN) {
                ws.send(content);
            } else {
                throw new Error('Editor WebSocket is unavailable');
            }
            if (element.value !== content || activeDraftID !== draftID || activeGeneration !== generation) {
                throw new Error('Editor content changed');
            }
            const id = String(++actionCounter);
            return await new Promise((resolve, reject) => {
                const timeout = setTimeout(() => {
                    pendingActions.delete(id);
                    reject(new Error('Editor action timed out'));
                }, 30000);
                pendingActions.set(id, {content, resolve, reject, timeout});
                try {
                    ws.send(new TextEncoder().encode(PREFIX_PLUGIN + JSON.stringify({
                        id,
                        action: request.action,
                        start: request.start,
                        end: request.end,
                        data: request.data || '',
                        contentHash
                    })));
                } catch (error) {
                    clearTimeout(timeout);
                    pendingActions.delete(id);
                    reject(error);
                }
            });
        };
        const resetDraftState = () => {
            clearPendingSend();
            clearRetry();
            rejectPendingActions(new Error('Editor draft changed'));
            retryDelay = 1000;
            queuedAutoSave = false;
            if (activeSave) {
                const save = activeSave;
                activeSave = null;
                clearTimeout(save.timeout);
                save.resolve(false);
            }
            dirty = false;
            applyingRemote = false;
            fallbackDraftPending = true;
        };
        editorStates.set(element, {clearPendingSend, saveDraft, runAction, isDirty: () => dirty});

        const openWS = () => {
            try {
                handshakeComplete = false;
                ws = new WebSocket(`${window.location.protocol === "https:" ? "wss://" : "ws://"}${window.location.host}${wsPath}`);

                ws.onopen = () => {
                    console.log("Editor WebSocket opened");
                };

                ws.onclose = () => {
                    console.log("Editor WebSocket closed, reopening in 1 second");
                    handshakeComplete = false;
                    finishActiveSave(false);
                    rejectPendingActions(new Error('Editor WebSocket closed'));
                    clearRetry();
                    if (preview) {
                        previewContainer.classList.add('hide');
                        previewContainer.classList.remove('preview');
                        previewContainer.innerHTML = '';
                    }
                    ws = null;
                    setTimeout(openWS, 1000);
                };

                ws.onmessage = (evt) => {
                    const msg = evt.data;
                    if (sync && msg.startsWith(PREFIX_SAVED)) {
                        const saveId = msg.slice(PREFIX_SAVED.length);
                        if (saveId) finishActiveSave(true, saveId);
                    } else if (sync && msg.startsWith(PREFIX_SAVEFAILED)) {
                        const saveId = msg.slice(PREFIX_SAVEFAILED.length);
                        dirty = true;
                        if (saveId) finishActiveSave(false, saveId);
                    } else if (sync && msg.startsWith(PREFIX_CLEARED)) {
                        resetDraftState();
                        if (preview) {
                            previewContainer.classList.add('hide');
                            previewContainer.classList.remove('preview');
                            previewContainer.innerHTML = '';
                        }
                    } else if (sync && msg.startsWith(PREFIX_DRAFTGEN)) {
                        const newGeneration = msg.slice(PREFIX_DRAFTGEN.length);
                        if (newGeneration) {
                            if (newGeneration !== activeGeneration) resetDraftState();
                            activeGeneration = newGeneration;
                        }
                    } else if (sync && msg.startsWith(PREFIX_DRAFTS)) {
                        try {
                            updateDraftList(JSON.parse(msg.slice(PREFIX_DRAFTS.length)));
                        } catch (error) {
                            console.error('Failed to parse draft list:', error);
                        }
                    } else if (sync && msg.startsWith(PREFIX_DRAFT)) {
                        const newDraftID = msg.slice(PREFIX_DRAFT.length);
                        if (activeDraftID && newDraftID && activeDraftID !== newDraftID) {
                            resetDraftState();
                        }
                        updateActiveDraftID(newDraftID);
                        updateDraftSelection(newDraftID);
                    } else if (sync && msg.startsWith(PREFIX_SYNC)) {
                        handshakeComplete = true;
                        const newContent = msg.slice(PREFIX_SYNC.length);
                        if (fallbackDraftPending) {
                            fallbackDraftPending = false;
                            clearPendingSend();
                            clearRetry();
                            retryDelay = 1000;
                            queuedAutoSave = false;
                            dirty = false;
                            if (element.value !== newContent) {
                                applyingRemote = true;
                                execUndoableReplace(element, newContent, element.selectionStart);
                                applyingRemote = false;
                            }
                            return;
                        }
                        if (element.value !== newContent) {
                            if (dirty) {
                                runAutosave();
                                return;
                            }
                            applyingRemote = true;
                            execUndoableReplace(element, newContent, element.selectionStart);
                            applyingRemote = false;
                        }
                        dirty = false;
                    } else if (preview && msg.startsWith(PREFIX_PREVIEW)) {
                        previewContainer.classList.add('preview');
                        previewContainer.classList.remove('hide');
                        previewContainer.innerHTML = msg.slice(PREFIX_PREVIEW.length);
                    } else if (msg.startsWith(PREFIX_PLUGIN_RESULT)) {
                        let result;
                        try {
                            result = JSON.parse(msg.slice(PREFIX_PLUGIN_RESULT.length));
                        } catch (error) {
                            console.error('Failed to parse editor action result:', error);
                            return;
                        }
                        if (!result || typeof result !== 'object') return;
                        const pending = pendingActions.get(result.id);
                        if (!pending) return;
                        pendingActions.delete(result.id);
                        clearTimeout(pending.timeout);
                        if (result.error) {
                            pending.reject(new Error(result.error));
                        } else if (element.value !== pending.content) {
                            pending.reject(new Error('Editor content changed'));
                        } else if (typeof result.content === 'string') {
                            if (!Number.isInteger(result.cursor) || result.cursor < 0 || result.cursor > result.content.length) {
                                pending.reject(new Error('Invalid editor action result'));
                            } else {
                                execUndoableReplace(element, result.content, result.cursor);
                                pending.resolve(result);
                            }
                        } else if (typeof result.data === 'string') {
                            pending.resolve(result);
                        } else {
                            pending.reject(new Error('Invalid editor action result'));
                        }
                    } else if (msg.startsWith(PREFIX_FORMATTED)) {
                        const parts = msg.slice(PREFIX_FORMATTED.length).split(":");
                        const cursor = parseInt(parts.pop(), 10);
                        const newContent = parts.join(":");
                        execUndoableReplace(element, newContent, cursor);
                    } else if (msg === "triggerpreview") {
                        if (ws && ws.readyState === WebSocket.OPEN) {
                            ws.send(element.value);
                        }
                    }
                };

                ws.onerror = (evt) => {
                    console.log("Editor WebSocket error:", evt.data);
                };
            } catch (error) {
                console.error("Failed to create editor WebSocket:", error);
                setTimeout(openWS, 1000);
            }
        };

        openWS();

        element.addEventListener('input', () => {
            if (!applyingRemote) dirty = true;
            clearPendingSend();
            debounceTimeout = setTimeout(() => {
                debounceTimeout = null;
                if (sync) {
                    runAutosave();
                } else if (preview && ws && ws.readyState === WebSocket.OPEN) {
                    ws.send(element.value);
                }
            }, 500);
        });

        const toolbar = element.previousElementSibling;
        if (toolbar && toolbar.classList.contains('editor-toolbar')) {
            toolbar.addEventListener('click', (e) => {
                const btn = e.target.closest('button[data-action]');
                if (!btn) return;
                const action = btn.dataset.action;
                if (action === 'undo' || action === 'redo') {
                    element.focus();
                    document.execCommand(action);
                } else if (ws && ws.readyState === WebSocket.OPEN) {
                    const start = element.selectionStart;
                    const end = element.selectionEnd;
                    ws.send(`format:${action}:${start}:${end}:${element.value}`);
                }
            });
        }
    };

    const setupDraftSelector = () => {
        const select = document.getElementById('editor-drafts-select');
        if (!select) return;
        const form = select.closest('form');
        const hiddenDraft = document.getElementById('editor-drafts-current');
        const textarea = document.getElementById('editor-create');
        const editorState = textarea ? editorStates.get(textarea) : null;
        let navigating = false;

        if (hiddenDraft && hiddenDraft.value) {
            if (select.value !== hiddenDraft.value) select.value = hiddenDraft.value;
            const url = new URL(window.location.href);
            if (url.searchParams.has('draft') && url.searchParams.get('draft') !== hiddenDraft.value) {
                url.searchParams.set('draft', hiddenDraft.value);
                window.history.replaceState(null, '', url.toString());
            }
        }

        const clearPendingSend = () => {
            if (editorState) editorState.clearPendingSend();
        };

        const saveCurrentDraft = async () => {
            if (!form || !hiddenDraft || !textarea || !hiddenDraft.value) return true;
            if (!editorState) return false;
            if (!editorState.isDirty()) return true;
            if (!(await editorState.saveDraft())) {
                console.error('Failed to save draft');
                alert(form.dataset.savefailed || 'Failed to save draft');
                return false;
            }
            return true;
        };

        select.addEventListener('change', async () => {
            if (navigating) return;
            const previousDraft = hiddenDraft ? hiddenDraft.value : '';
            const selectedDraft = select.value;
            navigating = true;
            select.disabled = true;
            if (!(await saveCurrentDraft())) {
                if (previousDraft) select.value = previousDraft;
                navigating = false;
                select.disabled = false;
                return;
            }
            const url = new URL(window.location.href);
            url.searchParams.set('draft', selectedDraft);
            window.location.href = url.toString();
        });

        if (!form) return;
        form.addEventListener('submit', async (e) => {
            if (e.defaultPrevented) return;
            const submitter = e.submitter;
            if (!submitter) return;
            if (submitter.value === 'deletedraft') {
                if (navigating) {
                    e.preventDefault();
                    return;
                }
                clearPendingSend();
                return;
            }
            if (submitter.value !== 'newdraft') return;
            e.preventDefault();
            if (navigating) return;
            navigating = true;
            select.disabled = true;
            if (!(await saveCurrentDraft())) {
                navigating = false;
                select.disabled = false;
                return;
            }
            const action = document.createElement('input');
            action.type = 'hidden';
            action.name = 'editoraction';
            action.value = 'newdraft';
            form.appendChild(action);
            form.submit();
        });
    };

    const setupGeoButton = () => {
        const geoBtn = document.querySelector('#geobtn');
        const status = document.querySelector('#geostatus');

        geoBtn.addEventListener('click', () => {
            status.classList.add('hide');
            status.value = '';

            const success = (position) => {
                const { latitude, longitude } = position.coords;
                status.value = `geo:${latitude},${longitude}`;
                status.classList.remove('hide');
            };

            const error = () => {
                alert(geoBtn.dataset.failed);
            };

            if (navigator.geolocation) {
                navigator.geolocation.getCurrentPosition(success, error);
            } else {
                alert(geoBtn.dataset.notsupported);
            }
        });
    };

    const setupTemplateButton = () => {
        document.querySelector('#templatebtn').addEventListener('confirmed', () => {
            const area = document.querySelector('#editor-create');
            area.value = area.dataset.template;
            area.dispatchEvent(new Event('input', {bubbles: true}));
        });
    };

    window.goBlogEditor = Object.freeze({
        applyAction: (element, request) => {
            const state = editorStates.get(element);
            if (!state) return Promise.reject(new Error('Editor WebSocket is not available'));
            return state.runAction(request);
        }
    });

    document.querySelectorAll('#editor-create, #editor-update').forEach(setupWS);
    setupDraftSelector();
    setupGeoButton();
    setupTemplateButton();
})();