-- Tool Approvals (#72): an External Tool call of a streamed Agent Answer waits
-- for the asking Principal's yes or no before it runs. A pending approval is
-- stored here so a client that reconnects can read it with GET
-- /tool-approvals/{id} and the answer's SSE stream replays its event. An
-- approval that allows its tool for the rest of a Conversation leaves one row
-- in conversation_tool_allowances.
--
-- The row is not an FK to the answer: an answer is a buffer entry, not a
-- stored entity (ADR-0010). A pending approval does not survive a process
-- restart: the gate that would expire it is gone, so a row past its expiry
-- reads as expired and can no longer be resolved.
-- +goose Up
CREATE TABLE tool_approvals (
    id              uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    principal_id    uuid        NOT NULL REFERENCES principals (id) ON DELETE CASCADE,
    -- The streamed answer's ID, the one its events hub is keyed by.
    answer_id       uuid        NOT NULL,
    -- The Conversation the answer belongs to; NULL when it has none, and then
    -- remember has nowhere to apply.
    conversation_id uuid        NULL REFERENCES conversations (id) ON DELETE CASCADE,
    -- The model's call ID, so the stream events line up with this row.
    call_id         text        NOT NULL,
    -- The agent-facing External Tool name, <server>__<tool>.
    tool            text        NOT NULL,
    -- The exact JSON arguments the model passed to the tool.
    arguments       jsonb       NOT NULL DEFAULT '{}',
    status          text        NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'approved', 'rejected', 'expired')),
    -- Whether the decision also allows the tool for the rest of the
    -- Conversation.
    remember        boolean     NOT NULL DEFAULT false,
    created_at      timestamptz NOT NULL DEFAULT now(),
    expires_at      timestamptz NOT NULL,
    resolved_at     timestamptz NULL
);
COMMENT ON TABLE tool_approvals IS 'Tool Approvals: one Principal decision per External Tool call of a streamed Agent Answer';
COMMENT ON COLUMN tool_approvals.answer_id IS
    'Streamed answer ID, the key of its in-process events hub; not an FK because an answer is not a stored row (ADR-0010)';
COMMENT ON COLUMN tool_approvals.arguments IS
    'Exact JSON arguments the model passed to the External Tool; never logged';

CREATE TABLE conversation_tool_allowances (
    conversation_id uuid        NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    -- The agent-facing External Tool name.
    tool            text        NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (conversation_id, tool)
);
COMMENT ON TABLE conversation_tool_allowances IS
    'External Tools a Conversation lets run without a new Tool Approval';

-- +goose Down
DROP TABLE conversation_tool_allowances;
DROP TABLE tool_approvals;