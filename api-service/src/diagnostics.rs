use axum::{
    extract::{MatchedPath, Request},
    http::StatusCode,
    middleware::Next,
    response::Response,
    Json,
};
use serde_json::{json, Value};
use std::{
    collections::VecDeque,
    sync::{LazyLock, Mutex},
    time::SystemTime,
};

#[derive(Default)]
struct History {
    events: VecDeque<Value>,
    requests: u64,
    errors: u64,
}
static HISTORY: LazyLock<Mutex<History>> = LazyLock::new(Default::default);

impl History {
    fn record(&mut self, route: &str, status: u16) {
        self.requests += 1;
        self.errors += u64::from(status >= 500);
        if self.events.len() == 128 {
            self.events.pop_front();
        }
        self.events.push_back(json!({"timeUnixMs":SystemTime::now().duration_since(SystemTime::UNIX_EPOCH).unwrap_or_default().as_millis(),"route":route,"status":status}));
    }
    fn read(&self, q: Option<&str>) -> Result<Json<Value>, StatusCode> {
        let data = match q {
            None => json!({"events":self.events}),
            Some("metric=requests_total") => json!({"requests_total":self.requests}),
            Some("metric=server_errors_total") => json!({"server_errors_total":self.errors}),
            _ => return Err(StatusCode::BAD_REQUEST),
        };
        Ok(Json(json!({"scope":"api-process","data":data})))
    }
}

pub async fn observe(path: MatchedPath, req: Request, next: Next) -> Response {
    let response = next.run(req).await;
    // Only static route templates, never raw URLs, headers or bodies.
    if !matches!(response.status().as_u16(), 401 | 403) {
        HISTORY
            .lock()
            .unwrap()
            .record(path.as_str(), response.status().as_u16());
    }
    response
}

pub fn snapshot(query: Option<&str>) -> Result<Json<Value>, StatusCode> {
    HISTORY.lock().unwrap().read(query)
}

#[test]
fn bounded_and_selective() {
    let mut h = History::default();
    h.record("/first", 503);
    for _ in 0..128 {
        h.record("/next", 200);
    }
    let events = h.read(None).unwrap().0;
    assert_eq!(events["data"]["events"].as_array().unwrap().len(), 128);
    assert!(!events.to_string().contains("/first"));
    assert_eq!(
        h.read(Some("metric=server_errors_total")).unwrap().0["data"],
        json!({"server_errors_total":1})
    );
    assert_eq!(
        h.read(Some("metric=requests_total")).unwrap().0["data"],
        json!({"requests_total":129})
    );
    assert!(h.read(Some("metric=unknown")).is_err());
}
