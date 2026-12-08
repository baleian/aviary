//! The HTTP proxy through which the commands that people run reach out. A
//! command's network has only loopback, where the runner listens at ADDRESS,
//! which the command's environment names as the proxy of HTTP and HTTPS. The
//! runner connects for the command from the sandbox's network, where
//! Substrate's egress gateway applies the sandbox's policy, but not to the
//! sandbox itself, so that the command does not reach the runner or the
//! harness. It takes CONNECT, and plain requests for an absolute http URL,
//! and tells a Record of each once it is over.

use std::convert::Infallible;
use std::io;
use std::net::{IpAddr, Ipv4Addr, SocketAddr, SocketAddrV4, UdpSocket};
use std::pin::Pin;
use std::sync::Arc;
use std::sync::atomic::{AtomicU64, Ordering};
use std::task::{Context, Poll};
use std::time::{Duration, Instant};

use http_body_util::combinators::BoxBody;
use http_body_util::{BodyExt, Empty, Full};
use hyper::body::{Bytes, Incoming};
use hyper::header::{HOST, HeaderValue, PROXY_AUTHORIZATION};
use hyper::http::uri::PathAndQuery;
use hyper::service::service_fn;
use hyper::{Method, Request, Response, StatusCode, Uri};
use hyper_util::rt::TokioIo;
use serde::Serialize;
use tokio::io::{AsyncRead, AsyncWrite, ReadBuf};
use tokio::net::{TcpListener, TcpStream};
use tokio::sync::{mpsc, oneshot};
use tokio_util::sync::CancellationToken;

/// Where the runner listens in a command's network.
pub(crate) const ADDRESS: SocketAddrV4 = SocketAddrV4::new(Ipv4Addr::LOCALHOST, 3128);

/// Returns the variables that make a command's tools use the proxy, but for
/// the command's own network.
pub(crate) fn environment() -> Vec<(String, String)> {
    let proxy = format!("http://{ADDRESS}");
    let mut variables: Vec<(String, String)> =
        ["HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"]
            .map(|name| (name.to_owned(), proxy.clone()))
            .into();
    for name in ["NO_PROXY", "no_proxy"] {
        variables.push((name.to_owned(), "localhost,127.0.0.1,::1".to_owned()));
    }
    // Node.js uses the proxy only when asked to.
    variables.push(("NODE_USE_ENV_PROXY".to_owned(), "1".to_owned()));
    variables
}

/// A request that the proxy passed on for the command, or refused, as the
/// runner tells it once the request is over.
#[derive(Debug, Default, Serialize)]
pub(crate) struct Record {
    /// CONNECT, or the method of a plain request.
    method: String,
    /// The host and port that the request names.
    host: String,
    port: u16,
    /// The path of a plain request, with its query.
    #[serde(skip_serializing_if = "String::is_empty")]
    path: String,
    /// The address to which the runner connected.
    #[serde(skip_serializing_if = "String::is_empty")]
    address: String,
    /// The status of the proxy's answer.
    status: u16,
    /// The bytes that went to the host and came from it.
    sent: u64,
    received: u64,
    duration_ms: u64,
    /// Why the proxy refused the request, or could not pass it on.
    #[serde(skip_serializing_if = "String::is_empty")]
    error: String,
}

/// The record of a request, which the proxy tells once the request is over.
struct Telling {
    record: Record,
    began: Instant,
    records: mpsc::Sender<Record>,
}

impl Telling {
    fn new(request: &Request<Incoming>, records: mpsc::Sender<Record>) -> Self {
        let target = request.uri();
        let mut record = Record {
            method: request.method().to_string(),
            ..Record::default()
        };
        if let Some(authority) = target.authority() {
            record.host = authority.host().to_owned();
            record.port = authority.port_u16().unwrap_or_default();
        }
        if request.method() != Method::CONNECT {
            record.path = target
                .path_and_query()
                .map_or("", PathAndQuery::as_str)
                .to_owned();
        }
        Self {
            record,
            began: Instant::now(),
            records,
        }
    }

    /// Notes the address to which the runner connected.
    fn connected(&mut self, connection: &TcpStream) {
        if let Ok(address) = connection.peer_addr() {
            self.record.address = address.to_string();
        }
    }

    /// Tells the record of a request that the proxy refused, and returns the
    /// answer to the command.
    async fn refused(mut self, refused: Refused) -> Response<Body> {
        self.record.error.clone_from(&refused.why);
        self.over(refused.status, &Counts::default()).await;
        refused.answer()
    }

    /// Tells the record of a request that is over, with its status and the
    /// bytes that passed.
    async fn over(mut self, status: StatusCode, counts: &Counts) {
        self.record.status = status.as_u16();
        self.record.sent = counts.sent.load(Ordering::Relaxed);
        self.record.received = counts.received.load(Ordering::Relaxed);
        self.record.duration_ms =
            u64::try_from(self.began.elapsed().as_millis()).unwrap_or(u64::MAX);
        let _ = self.records.send(self.record).await;
    }
}

/// The bytes that went to a host and came from it.
#[derive(Default)]
struct Counts {
    sent: AtomicU64,
    received: AtomicU64,
}

/// A connection to a host, which counts the bytes that it passes.
struct Counted {
    connection: TcpStream,
    counts: Arc<Counts>,
}

impl AsyncRead for Counted {
    fn poll_read(
        self: Pin<&mut Self>,
        context: &mut Context<'_>,
        buffer: &mut ReadBuf<'_>,
    ) -> Poll<io::Result<()>> {
        let this = self.get_mut();
        let before = buffer.filled().len();
        let polled = Pin::new(&mut this.connection).poll_read(context, buffer);
        let read = buffer.filled().len() - before;
        this.counts
            .received
            .fetch_add(read as u64, Ordering::Relaxed);
        polled
    }
}

impl AsyncWrite for Counted {
    fn poll_write(
        self: Pin<&mut Self>,
        context: &mut Context<'_>,
        data: &[u8],
    ) -> Poll<io::Result<usize>> {
        let this = self.get_mut();
        let polled = Pin::new(&mut this.connection).poll_write(context, data);
        if let Poll::Ready(Ok(written)) = polled {
            this.counts
                .sent
                .fetch_add(written as u64, Ordering::Relaxed);
        }
        polled
    }

    fn poll_flush(self: Pin<&mut Self>, context: &mut Context<'_>) -> Poll<io::Result<()>> {
        Pin::new(&mut self.get_mut().connection).poll_flush(context)
    }

    fn poll_shutdown(self: Pin<&mut Self>, context: &mut Context<'_>) -> Poll<io::Result<()>> {
        Pin::new(&mut self.get_mut().connection).poll_shutdown(context)
    }
}

type Body = BoxBody<Bytes, hyper::Error>;

/// Why the proxy does not pass a request on, as its answer to the command.
struct Refused {
    status: StatusCode,
    why: String,
}

impl Refused {
    fn new(status: StatusCode, why: String) -> Self {
        Self { status, why }
    }

    fn answer(self) -> Response<Body> {
        let mut answer = Response::new(
            Full::new(Bytes::from(self.why + "\n"))
                .map_err(|never| match never {})
                .boxed(),
        );
        *answer.status_mut() = self.status;
        answer
    }
}

/// The proxy of a command, which stops when it is dropped, with the
/// requests that it passes.
pub(crate) struct Proxy {
    stop: CancellationToken,
    accepting: CancellationToken,
}

impl Drop for Proxy {
    fn drop(&mut self) {
        self.stop.cancel();
    }
}

impl Proxy {
    /// Serves the commands that connect to the listener, and sends the
    /// record of each request to records.
    pub(crate) fn serve(
        listener: std::net::TcpListener,
        records: mpsc::Sender<Record>,
    ) -> io::Result<Self> {
        Self::serve_with(listener, records, dial)
    }

    /// Serves the listener, connecting with dial.
    fn serve_with<D, F>(
        listener: std::net::TcpListener,
        records: mpsc::Sender<Record>,
        dial: D,
    ) -> io::Result<Self>
    where
        D: Fn(String, u16) -> F + Clone + Send + Sync + 'static,
        F: Future<Output = Result<TcpStream, Refused>> + Send + 'static,
    {
        listener.set_nonblocking(true)?;
        let listener = TcpListener::from_std(listener)?;
        let stop = CancellationToken::new();
        let accepting = stop.child_token();
        tokio::spawn(accepting.clone().run_until_cancelled_owned(accept(
            listener,
            dial,
            records,
            stop.clone(),
        )));
        Ok(Self { stop, accepting })
    }

    /// Stops taking connections. The records end once the requests that the
    /// proxy passes then are over.
    pub(crate) fn close(&self) {
        self.accepting.cancel();
    }
}

/// Serves each connection to the listener.
async fn accept<D, F>(
    listener: TcpListener,
    dial: D,
    records: mpsc::Sender<Record>,
    stop: CancellationToken,
) where
    D: Fn(String, u16) -> F + Clone + Send + Sync + 'static,
    F: Future<Output = Result<TcpStream, Refused>> + Send + 'static,
{
    loop {
        let Ok((connection, _)) = listener.accept().await else {
            // Such as for running out of descriptors, which may pass.
            tokio::time::sleep(Duration::from_millis(100)).await;
            continue;
        };
        let (dial, records, stopping) = (dial.clone(), records.clone(), stop.clone());
        let service = service_fn(move |request| {
            let (dial, records, stop) = (dial.clone(), records.clone(), stopping.clone());
            async move { Ok::<_, Infallible>(pass(request, dial, records, stop).await) }
        });
        tokio::spawn(
            stop.clone().run_until_cancelled_owned(
                hyper::server::conn::http1::Builder::new()
                    .preserve_header_case(true)
                    .title_case_headers(true)
                    .serve_connection(TokioIo::new(connection), service)
                    .with_upgrades(),
            ),
        );
    }
}

/// Passes a request of the command on.
async fn pass<D, F>(
    request: Request<Incoming>,
    dial: D,
    records: mpsc::Sender<Record>,
    stop: CancellationToken,
) -> Response<Body>
where
    D: Fn(String, u16) -> F,
    F: Future<Output = Result<TcpStream, Refused>>,
{
    let telling = Telling::new(&request, records);
    if request.method() == Method::CONNECT {
        tunnel(request, dial, stop, telling).await
    } else {
        forward(request, dial, stop, telling).await
    }
}

/// Connects to the host and port that a CONNECT request names, and once the
/// command has the answer, passes the bytes of the connection both ways.
async fn tunnel<D, F>(
    request: Request<Incoming>,
    dial: D,
    stop: CancellationToken,
    mut telling: Telling,
) -> Response<Body>
where
    D: Fn(String, u16) -> F,
    F: Future<Output = Result<TcpStream, Refused>>,
{
    let Some((host, port)) = request
        .uri()
        .authority()
        .and_then(|authority| Some((authority.host().to_owned(), authority.port_u16()?)))
    else {
        let why = "a CONNECT request names a host and a port".to_owned();
        return telling
            .refused(Refused::new(StatusCode::BAD_REQUEST, why))
            .await;
    };
    let connection = match dial(host, port).await {
        Ok(connection) => connection,
        Err(refused) => return telling.refused(refused).await,
    };
    telling.connected(&connection);
    let counts = Arc::new(Counts::default());
    let mut upstream = Counted {
        connection,
        counts: counts.clone(),
    };
    tokio::spawn(stop.run_until_cancelled_owned(async move {
        if let Ok(upgraded) = hyper::upgrade::on(request).await {
            let _ = tokio::io::copy_bidirectional(&mut TokioIo::new(upgraded), &mut upstream).await;
        }
        telling.over(StatusCode::OK, &counts).await;
    }));
    Response::new(Empty::new().map_err(|never| match never {}).boxed())
}

/// Sends a plain request for an absolute http URL to its host, as a request
/// for its path, and answers with the host's answer.
async fn forward<D, F>(
    mut request: Request<Incoming>,
    dial: D,
    stop: CancellationToken,
    mut telling: Telling,
) -> Response<Body>
where
    D: Fn(String, u16) -> F,
    F: Future<Output = Result<TcpStream, Refused>>,
{
    let target = request.uri().clone();
    let (Some("http"), Some(authority)) = (target.scheme_str(), target.authority()) else {
        let why = "the proxy takes CONNECT, or a request for an absolute http URL".to_owned();
        return telling
            .refused(Refused::new(StatusCode::BAD_REQUEST, why))
            .await;
    };
    let (host, port) = (
        authority.host().to_owned(),
        authority.port_u16().unwrap_or(80),
    );
    telling.record.port = port;
    let connection = match dial(host.clone(), port).await {
        Ok(connection) => connection,
        Err(refused) => return telling.refused(refused).await,
    };
    telling.connected(&connection);
    let counts = Arc::new(Counts::default());
    let handshake = hyper::client::conn::http1::Builder::new()
        .preserve_header_case(true)
        .title_case_headers(true)
        .handshake(TokioIo::new(Counted {
            connection,
            counts: counts.clone(),
        }))
        .await;
    let (mut sender, connection) = match handshake {
        Ok(handshake) => handshake,
        Err(error) => return telling.refused(unpassed(&host, port, &error)).await,
    };
    // The host's answer, or why none came, which the record tells once the
    // connection to the host is over.
    let (answered, answer) = oneshot::channel::<Result<StatusCode, String>>();
    tokio::spawn(stop.run_until_cancelled_owned(async move {
        let _ = connection.await;
        let status = match answer.await {
            Ok(Ok(status)) => status,
            Ok(Err(why)) => {
                telling.record.error = why;
                StatusCode::BAD_GATEWAY
            }
            Err(_) => {
                telling.record.error = "the request ended before the host answered".to_owned();
                StatusCode::BAD_GATEWAY
            }
        };
        telling.over(status, &counts).await;
    }));
    let headers = request.headers_mut();
    if !headers.contains_key(HOST)
        && let Ok(value) = HeaderValue::from_str(authority.as_str())
    {
        headers.insert(HOST, value);
    }
    headers.remove("proxy-connection");
    headers.remove(PROXY_AUTHORIZATION);
    let path = target
        .path_and_query()
        .cloned()
        .unwrap_or_else(|| PathAndQuery::from_static("/"));
    *request.uri_mut() = Uri::from(path);
    match sender.send_request(request).await {
        Ok(response) => {
            let _ = answered.send(Ok(response.status()));
            response.map(BodyExt::boxed)
        }
        Err(error) => {
            let refused = unpassed(&host, port, &error);
            let _ = answered.send(Err(refused.why.clone()));
            refused.answer()
        }
    }
}

/// Returns the refusal of a request that the runner could not pass to the
/// host.
fn unpassed(host: &str, port: u16, error: &hyper::Error) -> Refused {
    let why = format!("the runner could not pass the request to {host}:{port}: {error}");
    Refused::new(StatusCode::BAD_GATEWAY, why)
}

/// Connects to the host's port from the sandbox's network, at the first of
/// its addresses that answers, unless the host is the sandbox itself.
async fn dial(host: String, port: u16) -> Result<TcpStream, Refused> {
    // The host of an IPv6 address is in brackets.
    let name = host.trim_start_matches('[').trim_end_matches(']');
    let addresses = tokio::net::lookup_host((name, port))
        .await
        .map_err(|error| {
            let why = format!("the runner could not find {host}: {error}");
            Refused::new(StatusCode::BAD_GATEWAY, why)
        })?;
    let mut failed = None;
    let mut own = false;
    for address in addresses {
        if local(address.ip()) {
            own = true;
            continue;
        }
        match TcpStream::connect(address).await {
            Ok(connection) => return Ok(connection),
            Err(error) => failed = Some(error),
        }
    }
    Err(match failed {
        Some(error) => Refused::new(
            StatusCode::BAD_GATEWAY,
            format!("the runner could not connect to {host}:{port}: {error}"),
        ),
        None if own => Refused::new(
            StatusCode::FORBIDDEN,
            format!("{host} is the sandbox itself, which the proxy does not connect to"),
        ),
        None => Refused::new(
            StatusCode::BAD_GATEWAY,
            format!("the runner found no address of {host}"),
        ),
    })
}

/// Reports whether the address is the sandbox's own: loopback, unspecified,
/// or that of one of its interfaces, which a socket can bind.
fn local(address: IpAddr) -> bool {
    let address = address.to_canonical();
    address.is_loopback()
        || address.is_unspecified()
        || UdpSocket::bind(SocketAddr::new(address, 0)).is_ok()
}

#[cfg(test)]
mod tests {
    use std::net::Ipv6Addr;

    use tokio::io::{AsyncBufReadExt, AsyncReadExt, AsyncWriteExt, BufReader};

    use super::*;

    /// Serves a proxy whose connections all go to the server, as the
    /// command's network would, and returns where it listens and the
    /// records that it tells.
    async fn proxy_to(server: SocketAddr) -> (Proxy, SocketAddr, mpsc::Receiver<Record>) {
        let listener = std::net::TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).unwrap();
        let address = listener.local_addr().unwrap();
        let (records, told) = mpsc::channel(16);
        let proxy = Proxy::serve_with(listener, records, move |host: String, port| async move {
            if host == "refused.example" {
                return Err(Refused::new(StatusCode::FORBIDDEN, "not here".to_owned()));
            }
            assert_eq!((host.as_str(), port), ("api.example.com", 8443));
            TcpStream::connect(server)
                .await
                .map_err(|error| Refused::new(StatusCode::BAD_GATEWAY, error.to_string()))
        })
        .unwrap();
        (proxy, address, told)
    }

    /// Returns the next record that the proxy tells.
    async fn next(told: &mut mpsc::Receiver<Record>) -> Record {
        tokio::time::timeout(Duration::from_secs(5), told.recv())
            .await
            .expect("timed out waiting for a record")
            .expect("the records ended")
    }

    /// Reads the head of an HTTP message, up to its empty line.
    async fn head(reader: &mut (impl AsyncBufReadExt + Unpin)) -> String {
        let mut head = String::new();
        loop {
            let mut line = String::new();
            reader.read_line(&mut line).await.unwrap();
            head += &line;
            if line == "\r\n" || line.is_empty() {
                return head;
            }
        }
    }

    #[tokio::test]
    async fn a_connect_request_passes_the_bytes_both_ways() {
        let server = TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).await.unwrap();
        let at = server.local_addr().unwrap();
        let (_proxy, address, mut told) = proxy_to(at).await;
        let echo = tokio::spawn(async move {
            let (mut connection, _) = server.accept().await.unwrap();
            let mut read = [0; 4];
            connection.read_exact(&mut read).await.unwrap();
            connection.write_all(b"pong!").await.unwrap();
        });
        let mut command = BufReader::new(TcpStream::connect(address).await.unwrap());
        command
            .write_all(
                b"CONNECT api.example.com:8443 HTTP/1.1\r\nHost: api.example.com:8443\r\n\r\n",
            )
            .await
            .unwrap();
        let answer = head(&mut command).await;
        assert!(answer.starts_with("HTTP/1.1 200"), "{answer}");
        command.write_all(b"ping").await.unwrap();
        let mut echoed = [0; 5];
        command.read_exact(&mut echoed).await.unwrap();
        assert_eq!(&echoed, b"pong!");
        echo.await.unwrap();
        drop(command);
        let record = next(&mut told).await;
        assert_eq!(
            (
                record.method.as_str(),
                record.host.as_str(),
                record.port,
                record.status
            ),
            ("CONNECT", "api.example.com", 8443, 200)
        );
        assert_eq!((record.sent, record.received), (4, 5));
        assert_eq!(record.address, at.to_string());
        assert!(
            record.path.is_empty() && record.error.is_empty(),
            "{record:?}"
        );
    }

    #[tokio::test]
    async fn a_plain_request_goes_to_its_host_for_its_path() {
        let server = TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).await.unwrap();
        let (_proxy, address, mut told) = proxy_to(server.local_addr().unwrap()).await;
        let answering = tokio::spawn(async move {
            let (connection, _) = server.accept().await.unwrap();
            let mut connection = BufReader::new(connection);
            let request = head(&mut connection).await;
            connection
                .write_all(
                    b"HTTP/1.1 200 OK\r\nContent-Length: 5\r\nConnection: close\r\n\r\nhello",
                )
                .await
                .unwrap();
            request
        });
        let mut command = BufReader::new(TcpStream::connect(address).await.unwrap());
        command
            .write_all(
                b"GET http://api.example.com:8443/v1/models?all=1 HTTP/1.1\r\n\
                  Host: api.example.com:8443\r\nProxy-Authorization: Basic eDp5\r\n\r\n",
            )
            .await
            .unwrap();
        let answer = head(&mut command).await;
        assert!(answer.starts_with("HTTP/1.1 200"), "{answer}");
        let mut body = [0; 5];
        command.read_exact(&mut body).await.unwrap();
        assert_eq!(&body, b"hello");
        let request = answering.await.unwrap();
        assert!(
            request.starts_with("GET /v1/models?all=1 HTTP/1.1\r\n"),
            "{request}"
        );
        assert!(
            request.contains("Host: api.example.com:8443\r\n"),
            "{request}"
        );
        assert!(
            !request.to_lowercase().contains("proxy-authorization"),
            "{request}"
        );
        let record = next(&mut told).await;
        assert_eq!(
            (
                record.method.as_str(),
                record.host.as_str(),
                record.port,
                record.path.as_str()
            ),
            ("GET", "api.example.com", 8443, "/v1/models?all=1")
        );
        assert_eq!(record.status, 200);
        assert_eq!(record.sent, request.len() as u64);
        assert!(record.received > 5, "{record:?}");
    }

    #[tokio::test]
    async fn a_request_that_is_not_passed_on_says_why() {
        let (_proxy, address, mut told) = proxy_to((Ipv4Addr::LOCALHOST, 1).into()).await;
        for (request, status) in [
            (
                "CONNECT refused.example:443 HTTP/1.1\r\nHost: refused.example:443\r\n\r\n",
                403,
            ),
            (
                "GET https://api.example.com/ HTTP/1.1\r\nHost: api.example.com\r\n\r\n",
                400,
            ),
            ("GET /local HTTP/1.1\r\nHost: localhost\r\n\r\n", 400),
        ] {
            let mut command = BufReader::new(TcpStream::connect(address).await.unwrap());
            command.write_all(request.as_bytes()).await.unwrap();
            let answer = head(&mut command).await;
            assert!(
                answer.starts_with(&format!("HTTP/1.1 {status}")),
                "{request}: {answer}"
            );
            let record = next(&mut told).await;
            assert_eq!(record.status, status, "{request}: {record:?}");
            assert!(
                !record.error.is_empty() && record.address.is_empty(),
                "{record:?}"
            );
        }
    }

    #[tokio::test]
    async fn a_closed_proxy_takes_no_more_connections_and_its_records_end() {
        let (proxy, address, mut told) = proxy_to((Ipv4Addr::LOCALHOST, 1).into()).await;
        proxy.close();
        let records_ended = tokio::time::timeout(Duration::from_secs(5), told.recv()).await;
        assert!(matches!(records_ended, Ok(None)), "{records_ended:?}");
        // The listener is gone, unless the closing has not reached it yet.
        tokio::time::sleep(Duration::from_millis(50)).await;
        assert!(TcpStream::connect(address).await.is_err());
    }

    #[tokio::test]
    async fn the_proxy_does_not_connect_to_the_sandbox_itself() {
        for address in [
            IpAddr::V4(Ipv4Addr::LOCALHOST),
            IpAddr::V4(Ipv4Addr::new(127, 0, 0, 53)),
            IpAddr::V4(Ipv4Addr::UNSPECIFIED),
            IpAddr::V6(Ipv6Addr::LOCALHOST),
            IpAddr::V6(Ipv4Addr::LOCALHOST.to_ipv6_mapped()),
        ] {
            assert!(local(address), "{address}");
        }
        // An address of the documentation, which no interface has.
        assert!(!local(IpAddr::V4(Ipv4Addr::new(192, 0, 2, 1))));
        let refused = dial("localhost".to_owned(), 8080).await.unwrap_err();
        assert_eq!(refused.status, StatusCode::FORBIDDEN, "{}", refused.why);
    }
}
