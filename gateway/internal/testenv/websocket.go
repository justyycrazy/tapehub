package testenv

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/coder/websocket"
)

type testWSConn struct{ conn *websocket.Conn }

func (c *testWSConn) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	return c.conn.Read(ctx)
}

func (c *testWSConn) WriteJSON(ctx context.Context, value any) error {
	content, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return c.conn.Write(ctx, websocket.MessageText, content)
}

func (c *testWSConn) Close() { _ = c.conn.Close(websocket.StatusNormalClosure, "") }

func websocketAccept(writer http.ResponseWriter, request *http.Request) (*testWSConn, error) {
	conn, err := websocket.Accept(writer, request, nil)
	return &testWSConn{conn: conn}, err
}
