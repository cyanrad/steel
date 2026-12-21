import type { ChatAttachment } from '../bindings/steel/internal/store/models.js';

export interface VisualMeta {
  label: string;
  color: string;
  glow: string;
}

export interface ChecklistItem {
  id?: string;
  text: string;
  activeForm?: string;
  status: 'pending' | 'in_progress' | 'completed' | 'cancelled' | string;
}

export interface ChecklistBlock {
  title?: string;
  items: ChecklistItem[];
  merge?: boolean;
}

export interface QuestionOption {
  id: string;
  label: string;
}

export interface QuestionItem {
  id: string;
  prompt: string;
  options?: QuestionOption[];
  allowMultiple?: boolean;
}

export interface QuestionBlock {
  questionId: string;
  title?: string;
  questions: QuestionItem[];
  status: 'pending' | 'answered' | 'skipped' | string;
  answers?: Record<string, string[]>;
  customText?: Record<string, string>;
  note?: string;
}

export interface AgentStreamEvent {
  runId: string;
  projectId?: string;
  chatId?: string;
  kind:
    | 'init'
    | 'thinking'
    | 'text'
    | 'tool_start'
    | 'tool_done'
    | 'image_generation'
    | 'checklist'
    | 'question_request'
    | 'question_resolved'
    | 'approval_request'
    | 'approval_resolved'
    | 'tickets_changed'
    | 'projects_changed'
    | 'pages_changed'
    | 'git_comments_changed'
    | 'done'
    | 'error'
    | 'chat_renamed'
    | 'message_summary'
    | 'computer_use_status';
  stepIndex?: number;
  partId?: string;
  conversationId?: string;
  delta?: string;
  toolName?: string;
  toolSummary?: string;
  toolOutput?: string;
  images?: ChatAttachment[];
  durationSeconds?: number;
  outputFile?: string;
  error?: string;
  approvalId?: string;
  action?: 'move' | 'delete' | 'tool' | 'active' | 'idle';
  ticketId?: string;
  ticketTitle?: string;
  targetStatus?: string;
  /** Tool approvals: requested capability ("computer" | "image"). */
  tool?: string;
  /** Tool approvals: the agent's one-line reason. */
  reason?: string;
  /** approval_resolved: true when the user accepted. */
  approved?: boolean;
  checklist?: ChecklistBlock;
  question?: QuestionBlock;
}

export const PROVIDER_META: Record<string, VisualMeta> = {
  gemini: {
    label: 'Gemini',
    color: '#60a5fa',
    glow: 'rgba(96, 165, 250, 0.4)',
  },
  claude: {
    label: 'Claude',
    color: '#fb923c',
    glow: 'rgba(251, 146, 60, 0.42)',
  },
  cursor: {
    label: 'Cursor',
    color: '#9ca3af',
    glow: 'rgba(156, 163, 175, 0.36)',
  },
  openai: {
    label: 'OpenAI',
    color: '#34d399',
    glow: 'rgba(52, 211, 153, 0.4)',
  },
};

export const EFFORT_META: Record<string, VisualMeta> = {
  low: {
    label: 'Low',
    color: '#a1a1aa',
    glow: 'rgba(161, 161, 170, 0.32)',
  },
  medium: {
    label: 'Medium',
    color: '#4ade80',
    glow: 'rgba(74, 222, 128, 0.4)',
  },
  high: {
    label: 'High',
    color: '#60a5fa',
    glow: 'rgba(96, 165, 250, 0.4)',
  },
  xhigh: {
    label: 'x High',
    color: '#c084fc',
    glow: 'rgba(192, 132, 252, 0.42)',
  },
  max: {
    label: 'Max',
    color: '#fb923c',
    glow: 'rgba(251, 146, 60, 0.42)',
  },
  ultra: {
    label: 'Ultra',
    color: '#f472b6',
    glow: 'rgba(244, 114, 182, 0.42)',
  },
};

export const FALLBACK_META: VisualMeta = {
  label: '',
  color: '#a1a1aa',
  glow: 'rgba(161, 161, 170, 0.32)',
};

export const providerMeta = (id: string, fallbackLabel: string): VisualMeta =>
  PROVIDER_META[id] ?? { ...FALLBACK_META, label: fallbackLabel };

export const effortMeta = (effort: string): VisualMeta =>
  EFFORT_META[effort] ?? { ...FALLBACK_META, label: effort };
