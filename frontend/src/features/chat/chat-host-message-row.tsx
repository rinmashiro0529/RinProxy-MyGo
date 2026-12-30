import { memo, useRef } from "react";
import { useChatStore } from "@/stores/chat-store";
import { usePreferencesStore } from "@/stores/preferences-store";
import { AssistantMessage } from "./assistant-message";
import { UserMessage } from "./user-message";

/**
 * Slice-isolated host message row subscribing ONLY to `s.messagesById[messageId]`.
 * Static historical messages never re-render when the active streaming row updates (INV-033).
 */
export const ChatHostMessageRow = memo(function ChatHostMessageRow({
  conversationId,
  messageId,
  isTailMessage,
  isConversationBusy,
}: {
  conversationId?: string;
  messageId: string;
  isTailMessage: boolean;
  isConversationBusy: boolean;
}) {
  const message = useChatStore((s) => s.messagesById[messageId]);
  const messageStyle = usePreferencesStore((s) => s.messageStyle);
  const serif = usePreferencesStore((s) => s.readingSerif);
  const fontSize = usePreferencesStore((s) => s.messageFontSize);

  const renderCountRef = useRef(0);
  renderCountRef.current += 1;

  if (!message) {
    return null;
  }

  const typography = { serif, fontSize };

  return message.role === "user" ? (
    <UserMessage
      message={message}
      conversationId={conversationId}
      isConversationBusy={isConversationBusy}
      messageStyle={messageStyle}
      typography={typography}
      renderCount={renderCountRef.current}
    />
  ) : (
    <AssistantMessage
      message={message}
      conversationId={conversationId}
      isTailMessage={isTailMessage}
      isConversationBusy={isConversationBusy}
      typography={typography}
      renderCount={renderCountRef.current}
    />
  );
});
