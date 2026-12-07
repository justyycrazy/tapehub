"""带假 socket 的 baostock SDK 替身：复现 SDK 的全局会话 socket 语义与三种卡死形态。

真实 SDK 的会话 socket 是模块级全局量、没有任何超时，且 connect / send / recv 都直接
作用在它上面。这里用同一套结构（baostock.common.context.default_socket）配一个可切换
行为的 FakeSocket，使看门狗与读超时在测试里走真实的多线程时序。
"""

import threading
import time
import types
from typing import Any

from stub_baostock import StubBaostock, StubResultData


class FakeSocket:
    """行为可切换的假 socket。

    mode:
      ok      正常：connect 立即成功，send 记录，recv 返回一行应答
      stall   recv 阻塞直到被 shutdown（模拟连接被黑洞：对端永不应答）
      spin    recv 立即返回空字节（模拟对端已关闭连接：SDK 的接收循环空转）
      hang    connect 永不返回直到被 shutdown（模拟上游节点不可达）

    与真实 socket 保持一致的两条语义，缺一条都会让卡死回归在测试里漏网：
    1. close() 不会唤醒另一线程里正阻塞的 recv/connect，只有 shutdown() 才会。所以
       “看门狗只 close 不 shutdown”的错误实现会让阻塞线程永远出不来。
    2. socket 被关闭后，在其上再调用 recv 抛 OSError；而关闭前已在空转的接收循环
       （对端已关闭）读到的仍是空字节，不会触发读超时。
    """

    def __init__(self) -> None:
        self.mode = "ok"
        self.timeout: float | None = None
        self._shutdown = threading.Event()
        self._closed = threading.Event()
        self.sent: list[bytes] = []
        self._lock = threading.Lock()
        self.connect_calls = 0
        self.recv_calls = 0
        self.shutdown_calls = 0

    @property
    def closed(self) -> threading.Event:
        """兼容既有断言：socket 已被关闭（close 或 shutdown 均计入）。"""
        return self._shutdown if self._shutdown.is_set() else self._closed

    # ---- socket API ----
    def settimeout(self, value: float | None) -> None:
        self.timeout = value

    def gettimeout(self) -> float | None:
        return self.timeout

    def shutdown(self, how: int) -> None:
        self.shutdown_calls += 1
        self._shutdown.set()

    def connect(self, address: Any) -> None:
        self.connect_calls += 1
        if self.mode == "hang":
            # 与真实的无超时 connect 一致：只有 socket 被 shutdown 才返回；close 不唤醒它。
            self._shutdown.wait()
            raise OSError("connect aborted: socket shut down")

    def send(self, data: bytes) -> int:
        with self._lock:
            self.sent.append(data)
        return len(data)

    def recv(self, bufsize: int) -> bytes:
        if self._closed.is_set():
            raise OSError("bad file descriptor")
        self.recv_calls += 1
        if self._shutdown.is_set():
            raise OSError("socket shut down")
        if self.mode == "stall":
            # 与真实的无超时 recv 一致：阻塞到被 shutdown。settimeout 生效时按超时返回。
            # 注意只等 _shutdown：仅被 close 的 socket 上，阻塞中的 recv 不会醒来。
            signaled = self._shutdown.wait(self.timeout)
            if signaled:
                raise OSError("socket shut down")
            raise TimeoutError("timed out")
        if self.mode == "spin":
            # 对端已关闭：recv 立即返回空字节。真实 socket 在此形态下不会触发读超时，
            # SDK 的接收循环会一直空转，直到 socket 被 shutdown/close。
            if self._closed.wait(0.001):  # 让出 CPU，避免测试进程被空转拖慢
                raise OSError("bad file descriptor")
            if self._shutdown.is_set():
                raise OSError("socket shut down")
            return b""
        return b"response\n"

    def close(self) -> None:
        self._closed.set()


def _send_msg(sock: FakeSocket, payload: bytes) -> bytes | None:
    """复现 SDK send_msg：收发一行报文，并且**吞掉一切异常**后返回 None。

    真实 SDK 在这里用裸 except 把 socket 超时、看门狗关闭 socket 等异常全部 print 掉再
    返回 None，上层再转成错误码 10002007（网络接收错误）。所以 socket 超时在真实 SDK 里
    不会作为异常冒出来，替身必须保持这一语义，否则测试会与真实行为脱节。
    """
    try:
        sock.send(payload)
        received = b""
        while True:
            received += sock.recv(8192)
            if received.endswith(b"\n"):
                return received
    except (TimeoutError, OSError):
        return None


def _network_error() -> StubResultData:
    """send_msg 返回 None 时 SDK 各查询函数给出的错误码。"""
    return StubResultData(error_code="10002007", error_msg="网络接收错误。")


class PagedStubResultData:
    """复现真实 SDK ResultData 的翻页语义。

    当前页读完后，只有恰好满页才经会话 socket 取下一页。取下一页时收发失败或应答报错，
    SDK 都直接返回 False 且不更新当前页——从返回值上与“确实没有下一页”无法区分；adapter
    靠“调用后仍握着已读完的满页”识别失败，替身必须保持这套状态语义。
    """

    def __init__(
        self,
        sdk: Any,
        fields: list[str],
        pages: list[list[list[Any]]],
        *,
        page_mode: str = "ok",
        page_error_code: str = "0",
    ) -> None:
        self._sdk = sdk
        self._pages = [list(page) for page in pages]
        self.fields = list(fields)
        self.data: list[Any] = self._pages.pop(0)
        self.cur_row_num = 0
        self.error_code = "0"
        self.error_msg = "success"
        self.page_mode = page_mode
        self.page_error_code = page_error_code
        self.page_requests = 0

    def next(self) -> bool:
        if len(self.data) == 0:
            return False
        if self.cur_row_num < len(self.data):
            return True
        if len(self.data) != self._sdk.page_size:
            return False
        sock = self._sdk.context.default_socket
        assert sock is not None
        sock.mode = self.page_mode
        self.page_requests += 1
        if _send_msg(sock, b"page") is None:
            return False
        if self.page_error_code != "0":
            self.error_code = self.page_error_code
            return False
        # 与真实 SDK 的 setData 一致：应答成功就换成新的列表，没有数据时是新的空列表。
        self.data = self._pages.pop(0) if self._pages else []
        self.cur_row_num = 0
        return len(self.data) > 0

    def get_row_data(self) -> list[Any]:
        row = self.data[self.cur_row_num]
        self.cur_row_num += 1
        return row


class SocketStubBaostock(StubBaostock):
    """在 StubBaostock 之上提供 baostock.common.context 模块与基于 FakeSocket 的阻塞语义。"""

    def __init__(self) -> None:
        super().__init__()
        self.sockets: list[FakeSocket] = []
        self.mode = "ok"
        self.login_mode = "ok"
        self.context = types.ModuleType("baostock.common.context")
        self.context.default_socket = None  # type: ignore[attr-defined]
        # 测试用的小页；adapter 从 SDK 的 contants 读取每页行数。
        self.page_size = 2
        self.contants = types.ModuleType("baostock.common.contants")
        self.contants.BAOSTOCK_PER_PAGE_COUNT = self.page_size  # type: ignore[attr-defined]
        self.paged: PagedStubResultData | None = None
        self._install_context()

    def _install_context(self) -> None:
        import sys

        common = types.ModuleType("baostock.common")
        common.context = self.context  # type: ignore[attr-defined]
        common.contants = self.contants  # type: ignore[attr-defined]
        sys.modules["baostock.common"] = common
        sys.modules["baostock.common.context"] = self.context

    def _new_socket(self, mode: str) -> FakeSocket:
        sock = FakeSocket()
        sock.mode = mode
        self.sockets.append(sock)
        self.context.default_socket = sock  # type: ignore[attr-defined]
        return sock

    def login(self) -> StubResultData:
        self.login_count += 1
        self.calls.append(("login", {}))
        # 与真实 SDK 一致：先创建 socket 并 connect，再收发登录报文；connect 失败被吞掉只打印。
        sock = self._new_socket(self.login_mode)
        try:
            sock.connect(("public-api.baostock.com", 10030))
        except OSError:
            pass
        if _send_msg(sock, b"login") is None:
            return _network_error()
        if self.login_error_code != "0":
            # 真实 SDK 登录失败时同样不关闭已创建的 socket。
            return StubResultData(error_code=self.login_error_code, error_msg=self.login_error_msg)
        return StubResultData()

    def query_history_k_data_plus(self, **kwargs: Any) -> StubResultData:
        self.calls.append(("query_history_k_data_plus", kwargs))
        sock = self.context.default_socket
        assert sock is not None
        sock.mode = self.mode
        if _send_msg(sock, b"query") is None:
            return _network_error()
        if self.pending_errors:
            return self.pending_errors.pop(0)
        if self.paged is not None:
            return self.paged
        return StubResultData(self.result.rows)


def wait_until(predicate: Any, timeout: float = 5.0) -> bool:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if predicate():
            return True
        time.sleep(0.01)
    return predicate()
