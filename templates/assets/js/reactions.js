(async () => {
    const reactions = document.querySelector('#reactions');
    const { path, allowed } = reactions.dataset;
    const buttons = new Map();
    const endpoint = '/-/reactions';

    const updateCounts = async (url, options) => {
        const response = await fetch(url, options);
        if (!response.ok) throw new Error(`HTTP error! status: ${response.status}`);
        const counts = await response.json();
        for (const [reaction, count] of Object.entries(counts)) {
            const button = buttons.get(reaction);
            if (button) {
                const text = `${reaction} ${count}`;
                if (button.textContent !== text) button.textContent = text;
            }
        }
    };

    for (const reaction of allowed.split(',')) {
        if (buttons.has(reaction)) continue;
        const button = document.createElement('button');
        button.type = 'button';
        button.textContent = reaction;
        button.dataset.reaction = reaction;
        buttons.set(reaction, button);
        button.addEventListener('click', async () => {
            button.disabled = true;
            try {
                await updateCounts(endpoint, { method: 'POST', body: new URLSearchParams({ path, reaction }) });
            } catch (error) {
                console.error('Error handling reaction click:', error);
            } finally {
                button.disabled = false;
            }
        });
        reactions.appendChild(button);
    }

    try {
        await updateCounts(`${endpoint}?${new URLSearchParams({ path })}`);
    } catch (error) {
        console.error('Error during initial update:', error);
    }
})();
