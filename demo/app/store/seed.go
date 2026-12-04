package store

import (
	"database/sql"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"
)

// Demo accounts. These are test credentials for a local demo with made-up data.
const (
	TeacherUser     = "teacher"
	TeacherPassword = "teacher"
	AdminUser       = "admin"
	AdminPassword   = "admin"
	StudentPassword = "student" // every student; usernames are s0001, s0002, ...
)

// StudentUser is the username of the n-th student (1-based).
func StudentUser(n int) string { return fmt.Sprintf("s%04d", n) }

// SeedConfig sizes the demo data. The zero value of Seed is a valid seed.
type SeedConfig struct {
	Students int    // 500 by default (the Staff Room reseeds with 5,000 / 50,000)
	Seed     uint64 // fixed: the same seed always gives the same rows
	// Hash turns a password into a stored hash (auth.Hash). It is called once per
	// role, and the hash is shared by every account of that role, so seeding 500
	// students does not run bcrypt 500 times.
	Hash func(password string) (string, error)
	// Progress, if set, is told how far seeding got: done out of total steps (one
	// step per student, one per course of attendance history, and a last one when
	// everything is saved, which on 50,000 students takes several seconds).
	Progress func(done, total int)
}

// DefaultStudents is the S8a data size.
const DefaultStudents = 500

// Seed counts, fixed for every data size.
const (
	CourseCount = 20
	NoticeCount = 150 // college-wide notices
	NoteCount   = 250 // course lecture notes
	ClassDays   = 24  // past class days of attendance per course
)

// LastClassDay is the most recent seeded class day (fixed, so the seed does not
// depend on today's date).
var LastClassDay = time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)

var depts = []string{"CSE", "ECE", "MECH", "CIVIL"}

var courseTitles = map[string][]string{
	"CSE":   {"Data Structures", "Operating Systems", "Database Systems", "Computer Networks", "Compiler Design"},
	"ECE":   {"Signals and Systems", "Digital Electronics", "Microprocessors", "Communication Systems", "VLSI Design"},
	"MECH":  {"Thermodynamics", "Fluid Mechanics", "Machine Design", "Manufacturing Processes", "Heat Transfer"},
	"CIVIL": {"Structural Analysis", "Surveying", "Geotechnical Engineering", "Transportation Engineering", "Concrete Technology"},
}

var topicWords = map[string][]string{
	"CSE":   {"arrays", "linked lists", "binary trees", "hashing", "scheduling", "paging", "deadlocks", "normalization", "indexing", "transactions", "routing", "TCP congestion", "parsing", "register allocation", "graphs", "sorting"},
	"ECE":   {"Fourier transform", "sampling", "convolution", "flip-flops", "counters", "Karnaugh maps", "interrupts", "assembly", "modulation", "noise", "antennas", "CMOS", "layout", "timing", "filters", "amplifiers"},
	"MECH":  {"entropy", "Carnot cycle", "Bernoulli equation", "viscosity", "gears", "bearings", "welding", "casting", "machining", "conduction", "convection", "radiation", "stress", "fatigue", "turbines", "boilers"},
	"CIVIL": {"beams", "trusses", "levelling", "theodolite", "soil compaction", "consolidation", "pavements", "traffic flow", "cement", "aggregates", "curing", "foundations", "retaining walls", "drainage", "surveying errors", "load paths"},
}

var firstNames = []string{"Aarav", "Diya", "Rohan", "Ananya", "Karthik", "Meera", "Arjun", "Priya", "Vikram", "Sneha",
	"Rahul", "Kavya", "Aditya", "Nisha", "Siddharth", "Pooja", "Varun", "Lakshmi", "Nikhil", "Divya",
	"Harish", "Swathi", "Manoj", "Deepa", "Sanjay", "Revathi", "Ashwin", "Keerthana", "Gokul", "Bhavana"}

var lastNames = []string{"Kumar", "Sharma", "Iyer", "Reddy", "Nair", "Menon", "Rao", "Pillai", "Gupta", "Das",
	"Krishnan", "Subramanian", "Patel", "Joshi", "Raman", "Bose", "Varma", "Chandran", "Mehta", "Srinivasan"}

var noticeSubjects = []string{"End-semester examination timetable", "Library hours extended", "Annual sports meet",
	"Hostel mess committee meeting", "Campus placement drive", "Guest lecture", "Fee payment deadline",
	"Scholarship applications open", "Cultural fest volunteers needed", "Blood donation camp",
	"Revaluation results published", "Holiday declared", "Laboratory safety instructions", "College bus route changes",
	"Alumni meet", "Internship opportunities", "Project review schedule", "Industrial visit", "NSS camp registration",
	"Workshop on technical writing"}

var places = []string{"main auditorium", "seminar hall", "library reading room", "Block A foyer", "placement cell", "open-air theatre", "conference room"}

var noticeSentences = []string{
	"All students of {dept} are requested to assemble in the {place} at {time}.",
	"The {subject} will be held on {date}.",
	"Students must carry their identity cards.",
	"Late submissions will not be accepted after {date}.",
	"For details, contact the office of the Dean of Students.",
	"Attendance for the session is compulsory for final-year students.",
	"Registration closes on {date}; forms are available at the {place}.",
	"Parents are welcome to attend.",
	"Please check the notice board in the {place} for the updated list.",
	"Class representatives should collect the circular from the department office.",
}

var noteSentences = []string{
	"This lecture covers {t1} and {t2}.",
	"We revisit {t1} with worked examples from the previous year's question papers.",
	"Read chapter {n} of the textbook before the next class.",
	"The assignment on {t2} is due on {date}.",
	"Key idea: {t1} depends on a careful treatment of {t3}.",
	"Tutorial problems on {t3} will be discussed on {date}.",
	"Slides and solved problems on {t2} are available in the department library.",
	"A short quiz on {t1} will be held at the start of the next class.",
}

// Seed fills an empty database (from Open) with deterministic demo data.
func Seed(db *sql.DB, cfg SeedConfig) error {
	if cfg.Students <= 0 {
		cfg.Students = DefaultStudents
	}
	if cfg.Hash == nil {
		return fmt.Errorf("store: SeedConfig.Hash is nil")
	}
	hashes := map[string]string{}
	for role, pw := range map[string]string{RoleStudent: StudentPassword, RoleTeacher: TeacherPassword, RoleAdmin: AdminPassword} {
		h, err := cfg.Hash(pw)
		if err != nil {
			return err
		}
		hashes[role] = h
	}
	rng := rand.New(rand.NewPCG(cfg.Seed, 0x0c0ffee))
	progress := func(done int) {
		if cfg.Progress != nil {
			cfg.Progress(done, cfg.Students+CourseCount+1)
		}
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	s := seeder{tx: tx, rng: rng}

	s.exec(`INSERT INTO users (id, username, name, role, pw_hash) VALUES (1, ?, 'Dr. Lakshmi Narayanan', ?, ?)`, TeacherUser, RoleTeacher, hashes[RoleTeacher])
	s.exec(`INSERT INTO users (id, username, name, role, pw_hash) VALUES (2, ?, 'Office of the Principal', ?, ?)`, AdminUser, RoleAdmin, hashes[RoleAdmin])

	// Courses: five per department.
	type course struct {
		id    int
		dept  string
		title string
	}
	var courses []course
	byDept := map[string][]course{}
	for di, d := range depts {
		for i, title := range courseTitles[d] {
			c := course{id: len(courses) + 1, dept: d, title: title}
			courses = append(courses, c)
			byDept[d] = append(byDept[d], c)
			s.exec(`INSERT INTO courses (id, code, title, dept, faculty) VALUES (?, ?, ?, ?, ?)`,
				c.id, fmt.Sprintf("%s%d0%d", d[:2], di+2, i+1), title, d, "Dr. "+s.pick(firstNames)+" "+s.pick(lastNames))
		}
	}

	// Students: each takes four of the five courses of their department.
	insUser := s.prepare(`INSERT INTO users (id, username, name, role, pw_hash) VALUES (?, ?, ?, ?, ?)`)
	insStudent := s.prepare(`INSERT INTO students (id, user_id, roll_no, name, dept, year) VALUES (?, ?, ?, ?, ?, ?)`)
	insEnroll := s.prepare(`INSERT INTO enrollments (student_id, course_id) VALUES (?, ?)`)
	enrolled := make([][]int, len(courses)+1) // course id → student ids
	rate := make([]float64, cfg.Students+1)   // student id → chance of being present
	for n := 1; n <= cfg.Students; n++ {
		uid := n + 2
		name := s.pick(firstNames) + " " + s.pick(lastNames)
		d := depts[n%len(depts)]
		year := 1 + s.rng.IntN(4)
		s.stmt(insUser, uid, StudentUser(n), name, RoleStudent, hashes[RoleStudent])
		s.stmt(insStudent, n, uid, fmt.Sprintf("%d%s%04d", 2027-year, d, n), name, d, year)
		skip := s.rng.IntN(5)
		for i, c := range byDept[d] {
			if i != skip {
				s.stmt(insEnroll, n, c.id)
				enrolled[c.id] = append(enrolled[c.id], n)
			}
		}
		rate[n] = 0.55 + 0.43*s.rng.Float64()
		if n%500 == 0 {
			progress(n)
		}
	}
	progress(cfg.Students)

	// Attendance history: ClassDays weekdays up to LastClassDay for every course.
	days := ClassDates(ClassDays)
	insAtt := s.prepare(`INSERT INTO attendance (course_id, date, student_id, present) VALUES (?, ?, ?, ?)`)
	for ci, c := range courses {
		progress(cfg.Students + ci)
		for _, day := range days {
			for _, sid := range enrolled[c.id] {
				present := 0
				if s.rng.Float64() < rate[sid] {
					present = 1
				}
				s.stmt(insAtt, c.id, day, sid, present)
			}
		}
	}

	// Notice board: college notices and course notes, spread over a semester.
	insNotice := s.prepare(`INSERT INTO notices (id, kind, title, body, author, course_id, posted) VALUES (?, ?, ?, ?, ?, ?, ?)`)
	semStart := time.Date(2026, 7, 1, 9, 0, 0, 0, time.UTC)
	posted := func() string { // office hours, 09:00–17:00, on one of 150 days
		day := semStart.AddDate(0, 0, s.rng.IntN(150))
		return day.Add(time.Duration(s.rng.IntN(8*60)) * time.Minute).Format("2006-01-02 15:04")
	}
	id := 0
	for i := 0; i < NoticeCount; i++ {
		id++
		subj := s.pick(noticeSubjects)
		body := s.paragraph(noticeSentences, 3+s.rng.IntN(4), map[string]string{"{subject}": strings.ToLower(subj)})
		s.stmt(insNotice, id, KindNotice, subj, body, "Office of the Principal", nil, posted())
	}
	lecture := map[int]int{}
	for i := 0; i < NoteCount; i++ {
		id++
		c := courses[s.rng.IntN(len(courses))]
		lecture[c.id]++
		words := topicWords[c.dept]
		p := s.rng.Perm(len(words)) // three different topics
		t1, t2, t3 := words[p[0]], words[p[1]], words[p[2]]
		title := fmt.Sprintf("%s, lecture %d: %s and %s", c.title, lecture[c.id], t1, t2)
		body := s.paragraph(noteSentences, 4+s.rng.IntN(4), map[string]string{"{t1}": t1, "{t2}": t2, "{t3}": t3})
		s.stmt(insNotice, id, KindNote, title, body, "Course faculty", c.id, posted())
	}
	if s.err != nil {
		return s.err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	progress(cfg.Students + CourseCount + 1)
	return nil
}

// ClassDates returns the last n weekdays up to LastClassDay, oldest first, as
// YYYY-MM-DD.
func ClassDates(n int) []string {
	out := make([]string, n)
	d := LastClassDay
	for i := n - 1; i >= 0; {
		if wd := d.Weekday(); wd != time.Saturday && wd != time.Sunday {
			out[i] = d.Format(time.DateOnly)
			i--
		}
		d = d.AddDate(0, 0, -1)
	}
	return out
}

// seeder keeps the first error, so Seed reads as a straight list of inserts.
type seeder struct {
	tx  *sql.Tx
	rng *rand.Rand
	err error
}

func (s *seeder) exec(q string, args ...any) {
	if s.err == nil {
		_, s.err = s.tx.Exec(q, args...)
	}
}

func (s *seeder) prepare(q string) *sql.Stmt {
	if s.err != nil {
		return nil
	}
	st, err := s.tx.Prepare(q)
	s.err = err
	return st
}

func (s *seeder) stmt(st *sql.Stmt, args ...any) {
	if s.err == nil {
		_, s.err = st.Exec(args...)
	}
}

func (s *seeder) pick(xs []string) string { return xs[s.rng.IntN(len(xs))] }

// paragraph joins n random sentences, filling {dept}, {place}, {time}, {date}, {n}
// and the extra placeholders given.
func (s *seeder) paragraph(sentences []string, n int, extra map[string]string) string {
	parts := make([]string, n)
	for i := range parts {
		r := strings.NewReplacer(
			"{dept}", s.pick(depts),
			"{place}", s.pick(places),
			"{time}", fmt.Sprintf("%d:%02d %s", 9+s.rng.IntN(3), 15*s.rng.IntN(4), "am"),
			"{date}", LastClassDay.AddDate(0, 0, 3+s.rng.IntN(40)).Format("2 January 2006"),
			"{n}", fmt.Sprint(1+s.rng.IntN(12)),
		)
		text := r.Replace(s.pick(sentences))
		for k, v := range extra {
			text = strings.ReplaceAll(text, k, v)
		}
		parts[i] = text
	}
	return strings.Join(parts, " ")
}
