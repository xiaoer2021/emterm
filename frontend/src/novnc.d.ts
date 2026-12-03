// noVNC 是纯 JS 实现（打进 exe 里，用户不用装任何客户端），这里只补一份最小类型声明。
declare module '@novnc/novnc' {
  export interface RFBCredentials {
    username?: string;
    password?: string;
    target?: string;
  }

  export interface RFBOptions {
    credentials?: RFBCredentials;
    shared?: boolean;
    repeaterID?: string;
    wsProtocols?: string[];
  }

  export default class RFB {
    constructor(target: HTMLElement, url: string, options?: RFBOptions);

    viewOnly: boolean;
    focusOnClick: boolean;
    clipViewport: boolean;
    dragViewport: boolean;
    scaleViewport: boolean;
    resizeSession: boolean;
    showDotCursor: boolean;
    background: string;
    qualityLevel: number;
    compressionLevel: number;

    readonly connected: boolean;
    readonly name: string;
    readonly width: number;
    readonly height: number;

    addEventListener(type: string, handler: (e: Event) => void): void;
    removeEventListener(type: string, handler: (e: Event) => void): void;

    disconnect(): void;
    /** 服务端要密码时（credentialsrequired 事件之后）补发凭据，不必重连 */
    sendCredentials(credentials: RFBCredentials): void;
    sendCtrlAltDel(): void;
    sendKey(keysym: number, code: string | null, down?: boolean): void;
    clipboardPasteFrom(text: string): void;
    focus(): void;
    blur(): void;
  }
}
